package api

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	maxProjectListEntries = 2000
	dirBatchEntries       = 256
	maxProjectFileBytes   = 2 << 20
	maxProjectRawBytes    = 32 << 20
	maxProjectWindowLines = 2000
	maxProjectWindowBytes = 1 << 20
	binarySniffBytes      = 8000
	maxSearchEntries      = 20000
	maxSearchDepth        = 12
	maxSearchResults      = 50
)

var searchSkipDirs = map[string]bool{
	".git":          true,
	".hg":           true,
	".svn":          true,
	"node_modules":  true,
	".venv":         true,
	"venv":          true,
	"__pycache__":   true,
	".mypy_cache":   true,
	".pytest_cache": true,
	"dist":          true,
	"build":         true,
	".next":         true,
	".nuxt":         true,
	"target":        true,
	".cache":        true,
	".idea":         true,
}

var (
	errPathNotRelative   = errors.New("path must be relative to the project root")
	errPathEscapes       = errors.New("path escapes the project root")
	errPathEscapesLink   = errors.New("path escapes the project root by a symbolic link")
	errRootUnavailable   = errors.New("project root is no longer available")
	errNotADirectory     = errors.New("not a directory")
	errIsADirectory      = errors.New("path is a directory")
	errFileNotFound      = errors.New("file not found")
	errFileTooLarge      = errors.New("file is too large to preview")
	errFileTooLargeRaw   = errors.New("file is too large to open")
	errPathCannotResolve = errors.New("path cannot be resolved")
	errNotRegularFile    = errors.New("path is not a regular file")
)

type ProjectFileEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size,omitempty"`
}

type ProjectListing struct {
	Path      string             `json:"path"`
	Entries   []ProjectFileEntry `json:"entries"`
	Truncated bool               `json:"truncated"`
}

type ProjectFile struct {
	Path       string `json:"path"`
	Binary     bool   `json:"binary"`
	Size       int64  `json:"size"`
	Content    string `json:"content,omitempty"`
	TotalLines int    `json:"total_lines,omitempty"`
	Offset     int    `json:"offset,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

func foldPath(p string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func pathInsideRoot(root, target string) bool {
	rel, err := filepath.Rel(foldPath(root), foldPath(target))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func hasWindowsDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	return len(p) == 2 || p[2] == '/'
}

func resolveProjectPath(root, rel string) (string, error) {
	if strings.ContainsRune(rel, 0) {
		return "", errPathEscapes
	}
	if rel == "" || rel == "." {
		return filepath.Clean(root), nil
	}
	slashed := strings.ReplaceAll(rel, `\`, "/")
	if hasWindowsDrivePrefix(slashed) || filepath.IsAbs(slashed) || filepath.VolumeName(slashed) != "" {
		return "", errPathNotRelative
	}
	if strings.HasPrefix(slashed, "/") {
		return "", errPathNotRelative
	}
	joined := filepath.Clean(filepath.Join(root, filepath.FromSlash(slashed)))
	if !pathInsideRoot(root, joined) {
		return "", errPathEscapes
	}

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errRootUnavailable
	}
	realTarget, err := filepath.EvalSymlinks(joined)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return joined, nil
		}
		return "", errPathCannotResolve
	}
	if !pathInsideRoot(realRoot, realTarget) {
		return "", errPathEscapesLink
	}
	return joined, nil
}

func projectRelPath(root, abs string) string {
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return filepath.ToSlash(abs)
	}
	if rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func listProjectDir(root, rel string, showHidden bool) (*ProjectListing, error) {
	abs, err := resolveProjectPath(root, rel)
	if err != nil {
		return nil, err
	}
	info, statErr := os.Stat(abs)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, errFileNotFound
		}
		return nil, statErr
	}
	if !info.IsDir() {
		return nil, errNotADirectory
	}

	dir, openErr := os.Open(abs)
	if openErr != nil {
		return nil, openErr
	}
	defer dir.Close()

	listing := &ProjectListing{
		Path:    projectRelPath(root, abs),
		Entries: make([]ProjectFileEntry, 0, min(maxProjectListEntries, dirBatchEntries)),
	}
collect:
	for {
		batch, readErr := dir.ReadDir(dirBatchEntries)
		for _, e := range batch {
			name := e.Name()
			if !showHidden && strings.HasPrefix(name, ".") {
				continue
			}
			if len(listing.Entries) >= maxProjectListEntries {
				listing.Truncated = true
				break collect
			}
			full := filepath.Join(abs, name)
			relPath := projectRelPath(root, full)

			if e.Type()&os.ModeSymlink != 0 {
				if _, linkErr := resolveProjectPath(root, relPath); linkErr != nil {
					continue
				}
				target, statErr := os.Stat(full)
				if statErr != nil {
					continue
				}
				if target.IsDir() {
					listing.Entries = append(listing.Entries, ProjectFileEntry{Name: name, Path: relPath, Type: "dir"})
				} else {
					listing.Entries = append(listing.Entries, ProjectFileEntry{Name: name, Path: relPath, Type: "file", Size: target.Size()})
				}
				continue
			}
			if e.IsDir() {
				listing.Entries = append(listing.Entries, ProjectFileEntry{Name: name, Path: relPath, Type: "dir"})
				continue
			}
			var size int64
			if fi, statErr := e.Info(); statErr == nil {
				size = fi.Size()
			}
			listing.Entries = append(listing.Entries, ProjectFileEntry{Name: name, Path: relPath, Type: "file", Size: size})
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}

	sort.SliceStable(listing.Entries, func(i, j int) bool {
		a, b := listing.Entries[i], listing.Entries[j]
		if a.Type != b.Type {
			return a.Type == "dir"
		}
		la, lb := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if la != lb {
			return la < lb
		}
		return a.Name < b.Name
	})
	return listing, nil
}

func searchProjectFiles(ctx context.Context, root, query string, limit int) ([]ProjectFileEntry, bool, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if limit <= 0 || limit > maxSearchResults {
		limit = maxSearchResults
	}
	if realRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = realRoot
	} else {
		return nil, false, errRootUnavailable
	}
	if q == "" {
		listing, err := listProjectDir(root, "", false)
		if err != nil {
			return nil, false, err
		}
		out := make([]ProjectFileEntry, 0, len(listing.Entries))
		for _, e := range listing.Entries {
			if e.Type != "file" {
				continue
			}
			if len(out) >= limit {
				return out, true, nil
			}
			out = append(out, e)
		}
		return out, false, nil
	}

	type hit struct {
		entry ProjectFileEntry
		score int
	}
	var hits []hit
	visited := 0
	truncated := false

	type frame struct {
		rel   string
		depth int
	}
	rootFS, rootErr := os.OpenRoot(root)
	if rootErr != nil {
		return nil, false, errRootUnavailable
	}
	defer rootFS.Close()

	stack := []frame{{rel: "", depth: 0}}
	for len(stack) > 0 {
		if ctx.Err() != nil {
			break
		}
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		dirRel := f.rel
		if dirRel == "" {
			dirRel = "."
		}
		dir, openErr := rootFS.Open(filepath.FromSlash(dirRel))
		if openErr != nil {
			continue
		}
		dirents, readErr := dir.ReadDir(-1)
		dir.Close()
		if readErr != nil {
			continue
		}
		for _, e := range dirents {
			visited++
			if visited > maxSearchEntries {
				truncated = true
				break
			}
			name := e.Name()
			childRel := name
			if f.rel != "" {
				childRel = f.rel + "/" + name
			}

			if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				if e.Type()&os.ModeSymlink != 0 {
					continue
				}
				if searchSkipDirs[name] {
					continue
				}
				if f.depth+1 > maxSearchDepth {
					continue
				}
				stack = append(stack, frame{rel: childRel, depth: f.depth + 1})
				continue
			}

			lowerName := strings.ToLower(name)
			lowerRel := strings.ToLower(childRel)
			var score int
			switch {
			case strings.HasPrefix(lowerName, q):
				score = 0
			case strings.Contains(lowerName, q):
				score = 1
			case strings.Contains(lowerRel, q):
				score = 2
			default:
				continue
			}
			var size int64
			if fi, err := e.Info(); err == nil {
				size = fi.Size()
			}
			hits = append(hits, hit{
				entry: ProjectFileEntry{Name: name, Path: childRel, Type: "file", Size: size},
				score: score,
			})
		}
		if truncated {
			break
		}
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score < hits[j].score
		}
		if len(hits[i].entry.Path) != len(hits[j].entry.Path) {
			return len(hits[i].entry.Path) < len(hits[j].entry.Path)
		}
		return hits[i].entry.Path < hits[j].entry.Path
	})

	out := make([]ProjectFileEntry, 0, limit)
	for _, h := range hits {
		if len(out) >= limit {
			truncated = true
			break
		}
		out = append(out, h.entry)
	}
	return out, truncated, nil
}

func openProjectFile(root, rel string, limit int64, tooLarge error) (*os.File, os.FileInfo, error) {
	abs, err := resolveProjectPath(root, rel)
	if err != nil {
		return nil, nil, err
	}
	info, statErr := os.Stat(abs)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, nil, errFileNotFound
		}
		return nil, nil, statErr
	}
	if info.IsDir() {
		return nil, nil, errIsADirectory
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errNotRegularFile
	}
	if info.Size() > limit {
		return nil, nil, tooLarge
	}
	f, openErr := openRefFile(root, rel)
	if openErr != nil {
		return nil, nil, openErr
	}
	return f, info, nil
}

func readProjectText(root, rel string) (*ProjectFile, error) {
	return readProjectTextWindow(root, rel, 0, 0)
}

func readProjectTextWindow(root, rel string, offset, limit int) (*ProjectFile, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = maxProjectWindowLines
	}
	f, info, err := openProjectFile(root, rel, maxProjectRawBytes, errFileTooLargeRaw)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := &ProjectFile{Path: projectRelPath(root, rel), Size: info.Size()}

	head := make([]byte, binarySniffBytes)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if looksBinary(head) {
		out.Binary = true
		return out, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	reader := bufio.NewReaderSize(f, 64<<10)
	var window strings.Builder
	lineNo := 0
	collected := 0
	windowBytes := 0
	invalidUTF8 := false

	for {
		line, readErr := reader.ReadString('\n')
		if line != "" {
			if !utf8.ValidString(line) {
				invalidUTF8 = true
			}
			if lineNo >= offset && collected < limit &&
				(collected == 0 || windowBytes+len(line) <= maxProjectWindowBytes) {
				window.WriteString(line)
				windowBytes += len(line)
				collected++
			}
			lineNo++
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, readErr
		}
	}

	if invalidUTF8 {
		out.Binary = true
		return out, nil
	}

	out.TotalLines = lineNo
	out.Offset = offset
	out.Content = window.String()
	out.Truncated = (lineNo - offset) > collected
	return out, nil
}

func looksBinary(head []byte) bool {
	for _, b := range head {
		if b == 0 {
			return true
		}
	}
	return false
}

func (h *SessionMapHandler) resolveReadRoot(r *http.Request, loc projectLocator) (root string, shadowView bool) {
	if loc.ID == "" || loc.RootPath == "" {
		return loc.RootPath, false
	}
	raw := r.URL.Query().Get("shadow")
	if raw != "1" && !strings.EqualFold(raw, "true") {
		return loc.RootPath, false
	}
	active, err := activeShadowRoot(r.Context(), shadowPythonClient, loc.ID, loc.RootPath)
	if err != nil || strings.TrimSpace(active) == "" {
		return loc.RootPath, false
	}
	return active, true
}

func (h *SessionMapHandler) requireProject(w http.ResponseWriter, r *http.Request) (loc projectLocator, ok bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return projectLocator{}, false
	}
	wsID := strings.TrimSpace(r.PathValue("id"))
	if wsID == "" {
		BadRequest(w, "project id is required")
		return projectLocator{}, false
	}
	if !smOwnsWorkspace(r, wsID, claims) {
		JSONWithCode(w, http.StatusNotFound, CodeNotFound, nil, "project not found")
		return projectLocator{}, false
	}
	loc, why := projectLocatorOf(r, wsID, claims)
	if why != nil {
		code := CodeNotFound
		status := http.StatusNotFound
		if errors.Is(why, errRootUnavailable) {
			code, status = CodeProjectRootUnavailable, http.StatusConflict
		}
		JSONWithCode(w, status, code, nil, why.Error())
		return projectLocator{}, false
	}
	return loc, true
}

func projectLocatorOf(r *http.Request, wsID string, claims *auth.Claims) (projectLocator, error) {
	if db.GlobalDBManager == nil {
		return projectLocator{}, errors.New("database unavailable")
	}
	row, err := db.GlobalDBManager.FetchOne(r.Context(),
		`SELECT id, COALESCE(root_path,'') AS root_path,
		        COALESCE(provider,'server') AS provider, COALESCE(device_id,'') AS device_id,
		        COALESCE(root_key,'') AS root_key
		   FROM session_map_workspaces
		  WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
		wsID, smTenantID(claims), claims.UserID)
	if err != nil || row == nil {
		return projectLocator{}, errors.New("project not found")
	}
	loc := projectLocator{
		ID:       stringOf(row["id"]),
		Provider: stringOf(row["provider"]),
		DeviceID: stringOf(row["device_id"]),
		RootPath: stringOf(row["root_path"]),
		RootKey:  stringOf(row["root_key"]),
	}
	if loc.Provider == "" {
		loc.Provider = smProviderServer
	}
	if loc.RootPath == "" {
		return projectLocator{}, errors.New("project has no root folder")
	}
	if loc.Provider == smProviderClient {
		return loc, nil
	}
	if !projectRootAllowed(smTenant(claims), claims.UserID, claims.Role, loc.RootPath) {
		return projectLocator{}, errors.New("project root is outside your isolated project directory")
	}
	info, statErr := os.Stat(loc.RootPath)
	if statErr != nil || !info.IsDir() {
		return projectLocator{}, errRootUnavailable
	}
	return loc, nil
}

func respondFileError(w http.ResponseWriter, err error, rel string) {
	switch {
	case errors.Is(err, errPathNotRelative), errors.Is(err, errPathEscapes), errors.Is(err, errPathEscapesLink):
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest,
			map[string]interface{}{"path": rel, "reason": err.Error()}, err.Error())
	case errors.Is(err, errPathCannotResolve):
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest,
			map[string]interface{}{"path": rel, "reason": err.Error()}, err.Error())
	case errors.Is(err, errNotADirectory), errors.Is(err, errIsADirectory):
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest,
			map[string]interface{}{"path": rel, "reason": err.Error()}, err.Error())
	case errors.Is(err, errNotRegularFile):
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest,
			map[string]interface{}{"path": rel, "reason": err.Error()}, err.Error())
	case errors.Is(err, errFileNotFound):
		JSONWithCode(w, http.StatusNotFound, CodeNotFound, map[string]interface{}{"path": rel}, "file not found")
	case errors.Is(err, errFileTooLarge):
		JSONWithCode(w, http.StatusRequestEntityTooLarge, CodeFileTooLarge,
			map[string]interface{}{"limit": maxProjectFileBytes}, "file is too large to preview")
	case errors.Is(err, errFileTooLargeRaw):
		JSONWithCode(w, http.StatusRequestEntityTooLarge, CodeFileTooLarge,
			map[string]interface{}{"limit": maxProjectRawBytes}, "file is too large to open")
	case errors.Is(err, errRootUnavailable):
		JSONWithCode(w, http.StatusConflict, CodeProjectRootUnavailable, nil, err.Error())
	default:
		logAndRespond(w, err, http.StatusInternalServerError, "project file operation failed")
	}
}

func (h *SessionMapHandler) ListProjectFiles(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	hidden := r.URL.Query().Get("hidden")
	showHidden := hidden == "1" || strings.EqualFold(hidden, "true")
	if loc.Provider == smProviderClient {
		clientListProjectFiles(w, r, loc, rel, showHidden)
		return
	}
	root, shadowView := h.resolveReadRoot(r, loc)

	listing, err := listProjectDir(root, rel, showHidden)
	if err != nil {
		respondFileError(w, err, rel)
		return
	}
	OK(w, map[string]interface{}{
		"root":      root,
		"path":      listing.Path,
		"entries":   listing.Entries,
		"truncated": listing.Truncated,
		"shadow":    shadowView,
	})
}

func (h *SessionMapHandler) SearchProjectFiles(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	q := r.URL.Query().Get("q")
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	if loc.Provider == smProviderClient {
		clientSearchProjectFiles(w, r, loc, q, limit)
		return
	}
	root, shadowView := h.resolveReadRoot(r, loc)
	hits, truncated, err := searchProjectFiles(r.Context(), root, q, limit)
	if err != nil {
		respondFileError(w, err, "")
		return
	}
	OK(w, map[string]interface{}{
		"root":      root,
		"files":     hits,
		"truncated": truncated,
		"shadow":    shadowView,
	})
}

func (h *SessionMapHandler) ReadProjectFile(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		BadRequest(w, "path is required")
		return
	}
	offset := 0
	if raw := r.URL.Query().Get("offset"); raw != "" {
		if n, convErr := strconv.Atoi(raw); convErr == nil && n > 0 {
			offset = n
		}
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, convErr := strconv.Atoi(raw); convErr == nil && n > 0 {
			limit = n
		}
	}
	if loc.Provider == smProviderClient {
		clientReadProjectFile(w, r, loc, rel, offset, limit)
		return
	}
	root, shadowView := h.resolveReadRoot(r, loc)
	file, err := readProjectTextWindow(root, rel, offset, limit)
	if err != nil {
		respondFileError(w, err, rel)
		return
	}
	payload := map[string]interface{}{
		"path":        file.Path,
		"binary":      file.Binary,
		"size":        file.Size,
		"content":     file.Content,
		"total_lines": file.TotalLines,
		"offset":      file.Offset,
		"truncated":   file.Truncated,
		"shadow":      shadowView,
	}
	OK(w, payload)
}

func (h *SessionMapHandler) RawProjectFile(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	if rel == "" {
		BadRequest(w, "path is required")
		return
	}
	if loc.Provider == smProviderClient {
		clientRawProjectFile(w, r, loc, rel)
		return
	}
	root, shadowView := h.resolveReadRoot(r, loc)
	f, info, err := openProjectFile(root, rel, maxProjectRawBytes, errFileTooLargeRaw)
	if err != nil {
		respondFileError(w, err, rel)
		return
	}
	defer f.Close()

	ctype := mime.TypeByExtension(strings.ToLower(filepath.Ext(rel)))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	if shadowView {
		w.Header().Set("X-Chiron-Shadow-View", "1")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, f)
}

func clientCall(r *http.Request, loc projectLocator, req deviceOpRequest) (deviceOpResponse, error) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		return deviceOpResponse{}, errors.New("missing auth context")
	}
	req.Root = loc.RootPath
	return deviceHubSingleton.Call(r.Context(), smTenant(claims), claims.UserID, loc.DeviceID, req)
}

func clientRelPath(rel string) string {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, `\`, "/"))
	return strings.TrimPrefix(rel, "/")
}

func clientBaseName(rel string) string {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[i+1:]
	}
	return rel
}

func clientListProjectFiles(w http.ResponseWriter, r *http.Request, loc projectLocator, rel string, showHidden bool) {
	rel = clientRelPath(rel)
	abs, ok := joinClientPath(loc.RootPath, rel)
	if !ok {
		BadRequest(w, "invalid path")
		return
	}
	resp, err := clientCall(r, loc, deviceOpRequest{Op: "list", Path: abs})
	if err != nil {
		if isDeviceNotFound(err) {
			JSONWithCode(w, http.StatusNotFound, CodeNotFound, map[string]interface{}{"path": rel}, "file not found")
			return
		}
		JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed, map[string]interface{}{"reason": err.Error()}, "device read failed")
		return
	}
	entries := make([]ProjectFileEntry, 0, len(resp.Entries))
	truncated := resp.Truncated
	for _, e := range resp.Entries {
		if !showHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		childRel := e.Name
		if rel != "" {
			childRel = rel + "/" + e.Name
		}
		typ := "file"
		if e.IsDir {
			typ = "dir"
		}
		entries = append(entries, ProjectFileEntry{Name: e.Name, Path: childRel, Type: typ, Size: e.Size})
		if len(entries) >= maxProjectListEntries {
			truncated = true
			break
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	OK(w, map[string]interface{}{
		"root":      loc.RootPath,
		"path":      rel,
		"entries":   entries,
		"truncated": truncated,
	})
}

func clientSearchProjectFiles(w http.ResponseWriter, r *http.Request, loc projectLocator, q string, limit int) {
	if limit <= 0 || limit > maxSearchResults {
		limit = maxSearchResults
	}
	resp, err := clientCall(r, loc, deviceOpRequest{Op: "walk", Path: loc.RootPath})
	if err != nil {
		JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed, map[string]interface{}{"reason": err.Error()}, "device walk failed")
		return
	}
	needle := strings.ToLower(strings.TrimSpace(q))
	hits := make([]ProjectFileEntry, 0, limit)
	truncated := resp.Truncated
	for _, e := range resp.Entries {
		if e.IsDir {
			continue
		}
		rel := clientRelPath(e.Name)
		if needle != "" && !strings.Contains(strings.ToLower(rel), needle) {
			continue
		}
		hits = append(hits, ProjectFileEntry{Name: clientBaseName(rel), Path: rel, Type: "file", Size: e.Size})
		if len(hits) >= limit {
			truncated = true
			break
		}
	}
	OK(w, map[string]interface{}{"root": loc.RootPath, "files": hits, "truncated": truncated})
}

func clientReadProjectFile(w http.ResponseWriter, r *http.Request, loc projectLocator, rel string, offset, limit int) {
	rel = clientRelPath(rel)
	abs, ok := joinClientPath(loc.RootPath, rel)
	if !ok {
		BadRequest(w, "invalid path")
		return
	}
	statResp, err := clientCall(r, loc, deviceOpRequest{Op: "stat", Path: abs})
	if err != nil {
		if isDeviceNotFound(err) {
			respondFileError(w, errFileNotFound, rel)
			return
		}
		JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed, map[string]interface{}{"reason": err.Error()}, "device read failed")
		return
	}
	if statResp.Stat == nil || statResp.Stat.IsDir {
		respondFileError(w, errNotADirectory, rel)
		return
	}
	if statResp.Stat.Size > maxProjectRawBytes {
		respondFileError(w, errFileTooLargeRaw, rel)
		return
	}
	readResp, err := clientCall(r, loc, deviceOpRequest{
		Op: "read", Path: abs, MaxBytes: statResp.Stat.Size + 1,
	})
	if err != nil {
		JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed, map[string]interface{}{"reason": err.Error()}, "device read failed")
		return
	}
	data, decErr := base64.StdEncoding.DecodeString(readResp.DataB64)
	if decErr != nil {
		JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed, nil, "invalid device response")
		return
	}
	out := &ProjectFile{Path: rel, Size: statResp.Stat.Size}
	head := data
	if len(head) > binarySniffBytes {
		head = head[:binarySniffBytes]
	}
	if looksBinary(head) || !utf8.Valid(data) {
		out.Binary = true
		OK(w, out)
		return
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = maxProjectWindowLines
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	out.TotalLines = len(lines)
	out.Offset = offset
	if offset >= len(lines) {
		out.Content = ""
		OK(w, out)
		return
	}
	end := offset + limit
	if end > len(lines) {
		end = len(lines)
	}
	var b strings.Builder
	bytesBudget := 0
	for i := offset; i < end; i++ {
		line := lines[i]
		if bytesBudget > 0 && bytesBudget+len(line)+1 > maxProjectWindowBytes {
			out.Truncated = true
			break
		}
		b.WriteString(line)
		b.WriteByte('\n')
		bytesBudget += len(line) + 1
	}
	out.Content = b.String()
	if end < len(lines) {
		out.Truncated = true
	}
	OK(w, out)
}

func clientRawProjectFile(w http.ResponseWriter, r *http.Request, loc projectLocator, rel string) {
	rel = clientRelPath(rel)
	abs, ok := joinClientPath(loc.RootPath, rel)
	if !ok {
		BadRequest(w, "invalid path")
		return
	}
	statResp, err := clientCall(r, loc, deviceOpRequest{Op: "stat", Path: abs})
	if err != nil {
		if isDeviceNotFound(err) {
			respondFileError(w, errFileNotFound, rel)
			return
		}
		JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed, map[string]interface{}{"reason": err.Error()}, "device read failed")
		return
	}
	if statResp.Stat == nil || statResp.Stat.IsDir {
		respondFileError(w, errNotADirectory, rel)
		return
	}
	if statResp.Stat.Size > 8<<20 {
		respondFileError(w, errFileTooLargeRaw, rel)
		return
	}
	readResp, err := clientCall(r, loc, deviceOpRequest{Op: "read", Path: abs, MaxBytes: 8 << 20})
	if err != nil {
		JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed, map[string]interface{}{"reason": err.Error()}, "device read failed")
		return
	}
	data, decErr := base64.StdEncoding.DecodeString(readResp.DataB64)
	if decErr != nil {
		JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed, nil, "invalid device response")
		return
	}
	ctype := mime.TypeByExtension(strings.ToLower(filepath.Ext(rel)))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func (h *SessionMapHandler) SearchProjectContent(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		BadRequest(w, "q is required")
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	if loc.Provider == smProviderClient {
		OK(w, map[string]any{"unsupported": true, "files": []ProjectContentHit{}, "truncated": false})
		return
	}
	hits, truncated, err := searchProjectContent(r.Context(), loc.RootPath, q, limit)
	if err != nil {
		respondFileError(w, err, "")
		return
	}
	OK(w, map[string]any{"files": hits, "truncated": truncated, "root": loc.RootPath})
}
