package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"golang.org/x/net/webdav"
)

const webdavMaxWriteBytes = 32 << 20

var (
	errDeviceListTruncated   = errors.New("device directory listing is truncated by the device bridge; refusing to serve a partial listing")
	errDeviceWriteConflict   = errors.New("device write conflict: file changed since this upload started")
	errDeviceHashUnsupported = errors.New("device bridge does not support the hash op")
)

var deviceWebDAVWriteConflicts atomic.Int64

func deviceWebDAVWriteConflictCount() int64 {
	return deviceWebDAVWriteConflicts.Load()
}

type deviceProject struct {
	ID       string
	Tenant   string
	User     string
	Provider string
	DeviceID string
	Root     string
}

func deviceProjectByID(ctx context.Context, id string) (deviceProject, bool) {
	if db.GlobalDBManager == nil || strings.TrimSpace(id) == "" {
		return deviceProject{}, false
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT id, tenant_id, COALESCE(user_id,'') AS user_id,
		        COALESCE(provider,'server') AS provider, COALESCE(device_id,'') AS device_id,
		        COALESCE(root_path,'') AS root_path
		   FROM session_map_workspaces WHERE id = $1`, id)
	if err != nil || row == nil {
		return deviceProject{}, false
	}
	p := deviceProject{
		ID:       stringOf(row["id"]),
		Tenant:   tenantStr(int16(intOf(row["tenant_id"]))),
		User:     stringOf(row["user_id"]),
		Provider: stringOf(row["provider"]),
		DeviceID: stringOf(row["device_id"]),
		Root:     stringOf(row["root_path"]),
	}
	return p, p.ID != ""
}

type deviceWebDAVFS struct {
	tenant string
	user   string
	device string
	root   string
}

func (fs *deviceWebDAVFS) call(ctx context.Context, req deviceOpRequest) (deviceOpResponse, error) {
	req.Root = fs.root
	return deviceHubSingleton.Call(ctx, fs.tenant, fs.user, fs.device, req)
}

func (fs *deviceWebDAVFS) abs(name string) (string, bool) {
	rel := strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "/")
	return joinClientPath(fs.root, rel)
}

func (fs *deviceWebDAVFS) hash(ctx context.Context, abs string) (hash string, exists bool, err error) {
	resp, err := fs.call(ctx, deviceOpRequest{Op: "hash", Path: abs})
	if err != nil {
		if isDeviceNotFound(err) {
			return "", false, nil
		}
		if strings.Contains(strings.ToLower(err.Error()), "unsupported") {
			return "", false, errDeviceHashUnsupported
		}
		return "", false, err
	}
	hash = strings.ToLower(strings.TrimSpace(resp.Hash))
	return hash, hash != "", nil
}

type deviceWebDAVWriteStateKey struct{}

type deviceWebDAVWriteState struct {
	mu          sync.Mutex
	ifMatch     string
	ifNoneMatch string
	newHash     string
	conflict    string
	replayed    bool
}

func deviceWebDAVWriteStateFrom(ctx context.Context) *deviceWebDAVWriteState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(deviceWebDAVWriteStateKey{}).(*deviceWebDAVWriteState)
	return state
}

func (s *deviceWebDAVWriteState) markConflict(reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.conflict == "" {
		s.conflict = reason
	}
	s.mu.Unlock()
}

func (s *deviceWebDAVWriteState) markNewHash(hash string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.newHash = hash
	s.mu.Unlock()
}

func (s *deviceWebDAVWriteState) markReplayed() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.replayed = true
	s.mu.Unlock()
}

func (s *deviceWebDAVWriteState) snapshot() (conflict, newHash string, replayed bool) {
	if s == nil {
		return "", "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conflict, s.newHash, s.replayed
}

type deviceWebDAVStatusWriter struct {
	http.ResponseWriter
	state       *deviceWebDAVWriteState
	wroteHeader bool
}

func (w *deviceWebDAVStatusWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	conflict, newHash, replayed := w.state.snapshot()
	switch {
	case conflict != "":
		w.Header().Del("ETag")
		w.Header().Set("X-Chiron-Device-Conflict", conflict)
		code = http.StatusPreconditionFailed
	case replayed:
		w.Header().Set("X-Chiron-Device-Write", "replayed")
	case newHash != "":
		w.Header().Set("X-Chiron-Device-Write", "written")
		w.Header().Set("ETag", `"`+newHash+`"`)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *deviceWebDAVStatusWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if conflict, _, _ := w.state.snapshot(); conflict != "" {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

func (w *deviceWebDAVStatusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *deviceWebDAVStatusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

const deviceWebDAVDebufferedResponseLimit = 16 << 20

type deviceWebDAVReadStateKey struct{}

type deviceWebDAVReadState struct {
	mu        sync.Mutex
	truncated string
}

func deviceWebDAVReadStateFrom(ctx context.Context) *deviceWebDAVReadState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(deviceWebDAVReadStateKey{}).(*deviceWebDAVReadState)
	return state
}

func (s *deviceWebDAVReadState) markTruncated(path string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.truncated == "" {
		s.truncated = path
	}
	s.mu.Unlock()
}

func (s *deviceWebDAVReadState) truncatedPath() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.truncated
}

type deviceWebDAVDeferredWriter struct {
	target   http.ResponseWriter
	header   http.Header
	body     bytes.Buffer
	code     int
	streamed bool
}

func newDeviceWebDAVDeferredWriter(target http.ResponseWriter) *deviceWebDAVDeferredWriter {
	return &deviceWebDAVDeferredWriter{target: target, header: make(http.Header)}
}

func (w *deviceWebDAVDeferredWriter) Header() http.Header { return w.header }

func (w *deviceWebDAVDeferredWriter) WriteHeader(code int) {
	if w.code == 0 {
		w.code = code
	}
}

func (w *deviceWebDAVDeferredWriter) Write(p []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	if !w.streamed {
		if w.body.Len()+len(p) <= deviceWebDAVDebufferedResponseLimit {
			return w.body.Write(p)
		}
		slog.Warn("device webdav: PROPFIND response exceeds buffer limit, falling back to streaming",
			"limit", deviceWebDAVDebufferedResponseLimit)
		w.startStream()
	}
	return w.target.Write(p)
}

func (w *deviceWebDAVDeferredWriter) Flush() {
	w.startStream()
	if flusher, ok := w.target.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *deviceWebDAVDeferredWriter) Unwrap() http.ResponseWriter {
	return w.target
}

func (w *deviceWebDAVDeferredWriter) startStream() {
	if w.streamed {
		return
	}
	w.streamed = true
	for k, values := range w.header {
		w.target.Header()[k] = values
	}
	if w.code == 0 {
		w.code = http.StatusOK
	}
	w.target.WriteHeader(w.code)
	if w.body.Len() > 0 {
		_, _ = w.target.Write(w.body.Bytes())
		w.body.Reset()
	}
}

func (w *deviceWebDAVDeferredWriter) commit(truncatedPath string) {
	if w.streamed {
		return
	}
	if truncatedPath != "" {
		w.header.Del("Content-Length")
		w.header.Set("Content-Type", "text/plain; charset=utf-8")
		w.header.Set("X-Chiron-Device-Truncated", "1")
		w.target.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w.target,
			"device bridge: directory listing truncated at %q; refusing partial listing\n", truncatedPath)
		return
	}
	for k, values := range w.header {
		w.target.Header()[k] = values
	}
	if w.code == 0 {
		w.code = http.StatusOK
	}
	w.target.WriteHeader(w.code)
	if w.body.Len() > 0 {
		_, _ = w.target.Write(w.body.Bytes())
	}
}

func (fs *deviceWebDAVFS) Mkdir(ctx context.Context, name string, _ os.FileMode) error {
	abs, ok := fs.abs(name)
	if !ok {
		return os.ErrPermission
	}
	_, err := fs.call(ctx, deviceOpRequest{Op: "mkdir", Path: abs})
	return err
}

func (fs *deviceWebDAVFS) RemoveAll(ctx context.Context, name string) error {
	abs, ok := fs.abs(name)
	if !ok {
		return os.ErrPermission
	}
	_, err := fs.call(ctx, deviceOpRequest{Op: "remove", Path: abs})
	return err
}

func (fs *deviceWebDAVFS) Rename(ctx context.Context, oldName, newName string) error {
	from, ok := fs.abs(oldName)
	if !ok {
		return os.ErrPermission
	}
	to, ok := fs.abs(newName)
	if !ok {
		return os.ErrPermission
	}
	_, err := fs.call(ctx, deviceOpRequest{Op: "rename", Path: from, To: to})
	return err
}

func (fs *deviceWebDAVFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	abs, ok := fs.abs(name)
	if !ok {
		return nil, os.ErrPermission
	}
	resp, err := fs.call(ctx, deviceOpRequest{Op: "stat", Path: abs})
	if err != nil {
		if isDeviceNotFound(err) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	if resp.Stat == nil {
		return nil, os.ErrNotExist
	}
	return deviceFileInfo{
		name: path.Base("/" + strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "/")),
		size: resp.Stat.Size,
		dir:  resp.Stat.IsDir,
	}, nil
}

func (fs *deviceWebDAVFS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	abs, ok := fs.abs(name)
	if !ok {
		return nil, os.ErrPermission
	}
	writable := flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC) != 0
	f := &deviceWebDAVFile{fs: fs, ctx: ctx, name: name, abs: abs, flag: flag, writable: writable}
	if flag&os.O_TRUNC != 0 && writable {
		f.dirty = true
	}
	if writable {
		if err := f.loadBaseVersion(ctx); err != nil {
			return nil, err
		}
	}
	if !writable || flag&(os.O_CREATE|os.O_TRUNC) == 0 {
		info, err := fs.Stat(ctx, name)
		if err != nil {
			if !(flag&os.O_CREATE != 0 && errors.Is(err, os.ErrNotExist)) {
				return nil, err
			}
		} else {
			f.info = info
		}
	}
	return f, nil
}

func (f *deviceWebDAVFile) loadBaseVersion(ctx context.Context) error {
	hash, exists, err := f.fs.hash(ctx, f.abs)
	if errors.Is(err, errDeviceHashUnsupported) {
		slog.Warn("device webdav: device bridge lacks hash op, conditional write disabled", "path", f.abs)
		return nil
	}
	if err != nil {
		return err
	}
	f.baseHash, f.baseExists = hash, exists
	return nil
}

type deviceWebDAVFile struct {
	fs         *deviceWebDAVFS
	ctx        context.Context
	name       string
	abs        string
	flag       int
	writable   bool
	dirty      bool
	pos        int64
	buf        []byte
	info       os.FileInfo
	dirs       []os.FileInfo
	dirPos     int
	baseHash   string
	baseExists bool
}

func (f *deviceWebDAVFile) Stat() (os.FileInfo, error) {
	if f.info != nil {
		return f.info, nil
	}
	info, err := f.fs.Stat(f.ctx, f.name)
	if err != nil {
		return nil, err
	}
	f.info = info
	return info, nil
}

func (f *deviceWebDAVFile) Readdir(count int) ([]os.FileInfo, error) {
	if f.dirs == nil {
		abs, ok := f.fs.abs(f.name)
		if !ok {
			return nil, os.ErrPermission
		}
		resp, err := f.fs.call(f.ctx, deviceOpRequest{Op: "list", Path: abs})
		if err != nil {
			return nil, err
		}
		if resp.Truncated {
			slog.Warn("device webdav: directory listing truncated by device bridge, refusing partial listing",
				"path", abs, "entries", len(resp.Entries))
			deviceWebDAVReadStateFrom(f.ctx).markTruncated(abs)
			f.dirs = nil
			f.dirPos = 0
			return nil, errDeviceListTruncated
		}
		f.dirs = make([]os.FileInfo, 0, len(resp.Entries))
		for _, e := range resp.Entries {
			f.dirs = append(f.dirs, deviceFileInfo{name: e.Name, size: e.Size, dir: e.IsDir})
		}
	}
	if count <= 0 {
		out := f.dirs[f.dirPos:]
		f.dirPos = len(f.dirs)
		return out, nil
	}
	if f.dirPos >= len(f.dirs) {
		return nil, io.EOF
	}
	end := f.dirPos + count
	if end > len(f.dirs) {
		end = len(f.dirs)
	}
	out := f.dirs[f.dirPos:end]
	f.dirPos = end
	return out, nil
}

func (f *deviceWebDAVFile) Read(p []byte) (int, error) {
	if f.writable && f.flag&os.O_WRONLY != 0 && f.flag&os.O_RDWR == 0 {
		return 0, os.ErrInvalid
	}
	if len(p) == 0 {
		return 0, nil
	}
	if len(p) > 8<<20 {
		p = p[:8<<20]
	}
	resp, err := f.fs.call(f.ctx, deviceOpRequest{
		Op: "read", Path: f.abs, Offset: f.pos, MaxBytes: int64(len(p)),
	})
	if err != nil {
		return 0, err
	}
	data, decErr := base64.StdEncoding.DecodeString(resp.DataB64)
	if decErr != nil {
		return 0, decErr
	}
	n := copy(p, data)
	f.pos += int64(n)
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (f *deviceWebDAVFile) Write(p []byte) (int, error) {
	if !f.writable {
		return 0, os.ErrPermission
	}
	if len(f.buf)+len(p) > webdavMaxWriteBytes {
		return 0, errors.New("file too large for device bridge (32MiB cap)")
	}
	f.buf = append(f.buf, p...)
	f.dirty = true
	return len(p), nil
}

func (f *deviceWebDAVFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		f.pos = offset
	case io.SeekCurrent:
		f.pos += offset
	case io.SeekEnd:
		if f.info != nil {
			f.pos = f.info.Size() + offset
		} else {
			f.pos = offset
		}
	}
	if f.pos < 0 {
		return 0, os.ErrInvalid
	}
	return f.pos, nil
}

func (f *deviceWebDAVFile) Close() error {
	if !f.writable || !f.dirty {
		return nil
	}
	if err := f.checkWritePreconditions(); err != nil {
		return err
	}
	if !f.dirty {
		return nil
	}
	req := deviceOpRequest{
		Op:           "write",
		Path:         f.abs,
		DataB64:      base64.StdEncoding.EncodeToString(f.buf),
		ExpectedHash: f.baseHash,
	}
	resp, err := f.fs.call(f.ctx, req)
	if err != nil {
		if isDeviceConflict(err) {
			deviceWebDAVWriteConflicts.Add(1)
			slog.Warn("device webdav: write conflict, file changed on device",
				"path", f.abs, "expected_hash", f.baseHash)
			f.markConflictOnDeviceChanged()
			return errDeviceWriteConflict
		}
		return err
	}
	f.dirty = false
	if state := deviceWebDAVWriteStateFrom(f.ctx); state != nil {
		state.markNewHash(strings.ToLower(strings.TrimSpace(resp.Hash)))
	}
	return nil
}

func (f *deviceWebDAVFile) checkWritePreconditions() error {
	state := deviceWebDAVWriteStateFrom(f.ctx)
	if state == nil {
		return nil
	}
	state.mu.Lock()
	ifMatch, ifNoneMatch := state.ifMatch, state.ifNoneMatch
	state.mu.Unlock()

	if matchNoneStar(ifNoneMatch) {
		if !f.baseExists {
			return nil
		}
		if f.bufferHash() == f.baseHash {
			f.dirty = false
			state.markReplayed()
			return nil
		}
		return f.conflict("if-none-match: file already exists")
	}
	if ifMatch == "" {
		return nil
	}
	tokens := parseETagList(ifMatch)
	verifiable, matched := false, false
	for _, token := range tokens {
		switch {
		case token == "*":
			verifiable = true
			if f.baseExists {
				matched = true
			}
		case isContentHashToken(token):
			verifiable = true
			if f.baseExists && token == f.baseHash {
				matched = true
			}
		}
	}
	if !verifiable || matched {
		return nil
	}
	if f.baseExists && f.bufferHash() == f.baseHash {
		f.dirty = false
		state.markReplayed()
		return nil
	}
	return f.conflict("if-match mismatch")
}

func (f *deviceWebDAVFile) conflict(reason string) error {
	deviceWebDAVWriteConflicts.Add(1)
	slog.Warn("device webdav: write precondition failed", "path", f.abs, "reason", reason)
	if state := deviceWebDAVWriteStateFrom(f.ctx); state != nil {
		state.markConflict(reason)
	}
	return errDeviceWriteConflict
}

func (f *deviceWebDAVFile) markConflictOnDeviceChanged() {
	if state := deviceWebDAVWriteStateFrom(f.ctx); state != nil {
		state.markConflict("expected_hash mismatch on device")
	}
}

func (f *deviceWebDAVFile) bufferHash() string {
	if !f.baseExists {
		return ""
	}
	sum := sha256.Sum256(f.buf)
	return hex.EncodeToString(sum[:])
}

func isDeviceConflict(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "conflict")
}

func isContentHashToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	for _, r := range token {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func matchNoneStar(header string) bool {
	for _, token := range parseETagList(header) {
		if token == "*" {
			return true
		}
	}
	return false
}

func parseETagList(header string) []string {
	header = strings.TrimSpace(header)
	if header == "" {
		return nil
	}
	parts := strings.Split(header, ",")
	tokens := make([]string, 0, len(parts))
	for _, part := range parts {
		token := strings.ToLower(strings.TrimSpace(part))
		token = strings.TrimPrefix(token, "w/")
		token = strings.Trim(token, `"`)
		token = strings.TrimSpace(token)
		if token != "" {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

type deviceFileInfo struct {
	name string
	size int64
	dir  bool
}

func (i deviceFileInfo) Name() string { return i.name }
func (i deviceFileInfo) Size() int64  { return i.size }
func (i deviceFileInfo) IsDir() bool  { return i.dir }
func (i deviceFileInfo) Sys() any     { return nil }
func (i deviceFileInfo) ModTime() time.Time {
	return time.Now()
}
func (i deviceFileInfo) Mode() os.FileMode {
	if i.dir {
		return os.ModeDir | 0o755
	}
	return 0o644
}

func isDeviceNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "no such file") ||
		strings.Contains(msg, "enoent")
}

var deviceWebDAVLockSystem = webdav.NewMemLS()

func DeviceWebDAVHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/v1/device-webdav/")
		if rest == r.URL.Path {
			http.NotFound(w, r)
			return
		}
		id := rest
		if i := strings.Index(rest, "/"); i >= 0 {
			id = rest[:i]
		}
		proj, ok := deviceProjectByID(r.Context(), id)
		if !ok || proj.Provider != smProviderClient || proj.DeviceID == "" {
			http.NotFound(w, r)
			return
		}
		fs := &deviceWebDAVFS{
			tenant: proj.Tenant, user: proj.User, device: proj.DeviceID, root: proj.Root,
		}
		serveDeviceWebDAV(w, r, "/v1/device-webdav/"+id, fs)
	}
}

func serveDeviceWebDAV(w http.ResponseWriter, r *http.Request, prefix string, fs *deviceWebDAVFS) {
	h := &webdav.Handler{
		Prefix:     prefix,
		FileSystem: fs,
		LockSystem: deviceWebDAVLockSystem,
	}
	switch r.Method {
	case http.MethodPut:
		state := &deviceWebDAVWriteState{
			ifMatch:     r.Header.Get("If-Match"),
			ifNoneMatch: r.Header.Get("If-None-Match"),
		}
		ctx := context.WithValue(r.Context(), deviceWebDAVWriteStateKey{}, state)
		h.ServeHTTP(&deviceWebDAVStatusWriter{ResponseWriter: w, state: state}, r.WithContext(ctx))
	case "PROPFIND":
		readState := &deviceWebDAVReadState{}
		ctx := context.WithValue(r.Context(), deviceWebDAVReadStateKey{}, readState)
		deferred := newDeviceWebDAVDeferredWriter(w)
		h.ServeHTTP(deferred, r.WithContext(ctx))
		deferred.commit(readState.truncatedPath())
	default:
		h.ServeHTTP(w, r)
	}
}
