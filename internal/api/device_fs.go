package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/gorilla/websocket"
)

var errDeviceOffline = errors.New("device_offline")

const (
	deviceFSProtocolVersion = 1
	deviceOpTimeout         = 15 * time.Second
	deviceReadMaxBytes      = 8 << 20
	deviceReadDeadline      = 90 * time.Second
	deviceHeartbeatInterval = 30 * time.Second
	deviceWriteTimeout      = 10 * time.Second
	deviceDisconnectedMsg   = "device disconnected"
)

type deviceFSTimings struct {
	readDeadline time.Duration
	heartbeat    time.Duration
	writeTimeout time.Duration
}

func (t deviceFSTimings) withDefaults() deviceFSTimings {
	if t.readDeadline <= 0 {
		t.readDeadline = deviceReadDeadline
	}
	if t.heartbeat <= 0 {
		t.heartbeat = deviceHeartbeatInterval
	}
	if t.writeTimeout <= 0 {
		t.writeTimeout = deviceWriteTimeout
	}
	return t
}

type deviceStat struct {
	Size  int64  `json:"size"`
	IsDir bool   `json:"is_dir"`
	Mode  string `json:"mode,omitempty"`
}

type deviceMeta struct {
	MtimeNS int64 `json:"mtime_ns,omitempty"`
	Mode    int   `json:"mode,omitempty"`
}

type deviceEntry struct {
	Name  string      `json:"name"`
	IsDir bool        `json:"is_dir"`
	Size  int64       `json:"size"`
	Meta  *deviceMeta `json:"meta,omitempty"`
}

type deviceOpRequest struct {
	ID           string      `json:"id"`
	Op           string      `json:"op"`
	Root         string      `json:"root,omitempty"`
	Path         string      `json:"path,omitempty"`
	To           string      `json:"to,omitempty"`
	MaxBytes     int64       `json:"max_bytes,omitempty"`
	Offset       int64       `json:"offset,omitempty"`
	DataB64      string      `json:"data_b64,omitempty"`
	ExpectedHash string      `json:"expected_hash,omitempty"`
	Meta         *deviceMeta `json:"meta,omitempty"`
	Args         []string    `json:"args,omitempty"`
	TimeoutMS    int         `json:"timeout_ms,omitempty"`
}

type deviceOpResponse struct {
	ID        string        `json:"id"`
	OK        bool          `json:"ok"`
	Error     string        `json:"error,omitempty"`
	Protocol  int           `json:"protocol,omitempty"`
	RootKey   string        `json:"root_key,omitempty"`
	CleanPath string        `json:"clean_path,omitempty"`
	Exists    bool          `json:"exists,omitempty"`
	IsDir     bool          `json:"is_dir,omitempty"`
	Stat      *deviceStat   `json:"stat,omitempty"`
	DataB64   string        `json:"data_b64,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	Entries   []deviceEntry `json:"entries,omitempty"`
	Hash      string        `json:"hash,omitempty"`
	Code      int           `json:"code,omitempty"`
	Stdout    string        `json:"stdout,omitempty"`
	Stderr    string        `json:"stderr,omitempty"`
}

type deviceConn struct {
	tenant string
	user   string
	device string
	ws     *websocket.Conn

	writeMu sync.Mutex
	pendMu  sync.Mutex
	pending map[string]chan deviceOpResponse
	closed  chan struct{}
	once    sync.Once
}

func (c *deviceConn) close() {
	c.once.Do(func() {
		close(c.closed)
		_ = c.ws.Close()
		c.pendMu.Lock()
		for id, ch := range c.pending {
			select {
			case ch <- deviceOpResponse{ID: id, OK: false, Error: deviceDisconnectedMsg}:
			default:
			}
			close(ch)
			delete(c.pending, id)
		}
		c.pendMu.Unlock()
	})
}

func (c *deviceConn) pendingCount() int {
	c.pendMu.Lock()
	defer c.pendMu.Unlock()
	return len(c.pending)
}

type deviceHub struct {
	mu      sync.Mutex
	conns   map[string]*deviceConn
	timings deviceFSTimings

	rdb        db.RedisClient
	instanceID string
	routeOnce  sync.Once
	pendMu     sync.Mutex
	pending    map[string]chan routedResponse
}

type routedRequest struct {
	ID     string          `json:"id"`
	From   string          `json:"from"`
	Tenant string          `json:"tenant"`
	User   string          `json:"user"`
	Device string          `json:"device"`
	Req    deviceOpRequest `json:"req"`
}

type routedResponse struct {
	ID    string           `json:"id"`
	Resp  deviceOpResponse `json:"resp"`
	Error string           `json:"error,omitempty"`
}

func newDeviceHub() *deviceHub {
	return &deviceHub{
		conns:   map[string]*deviceConn{},
		pending: map[string]chan routedResponse{},
		timings: deviceFSTimings{}.withDefaults(),
	}
}

func (h *deviceHub) timing() deviceFSTimings {
	return h.timings.withDefaults()
}

var deviceHubSingleton = newDeviceHub()

const deviceOwnerTTL = 5 * time.Minute

func deviceOwnerKey(tenant, user, device string) string {
	return db.RedisKey("device:fs:owner:") + deviceKey(tenant, user, device)
}

func deviceInstanceID() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("%s-%d", strings.NewReplacer(":", "-", " ", "-").Replace(host), os.Getpid())
}

func StartDeviceFSRouting(ctx context.Context, rdb db.RedisClient) {
	h := deviceHubSingleton
	if rdb == nil {
		return
	}
	h.rdb = rdb
	h.instanceID = deviceInstanceID()
	h.routeOnce.Do(func() {
		go h.subscribeRequests(ctx)
		go h.subscribeResponses(ctx)
	})
}

func (h *deviceHub) subscribeRequests(ctx context.Context) {
	ch := db.RedisKey("device:fs:req:") + h.instanceID
	ps := h.rdb.Subscribe(ctx, ch)
	defer ps.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ps.Channel():
			if !ok {
				return
			}
			h.handleRoutedRequest(ctx, msg.Payload)
		}
	}
}

func (h *deviceHub) subscribeResponses(ctx context.Context) {
	ch := db.RedisKey("device:fs:resp:") + h.instanceID
	ps := h.rdb.Subscribe(ctx, ch)
	defer ps.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ps.Channel():
			if !ok {
				return
			}
			var resp routedResponse
			if json.Unmarshal([]byte(msg.Payload), &resp) != nil {
				continue
			}
			h.pendMu.Lock()
			pending := h.pending[resp.ID]
			delete(h.pending, resp.ID)
			h.pendMu.Unlock()
			if pending != nil {
				pending <- resp
				close(pending)
			}
		}
	}
}

func (h *deviceHub) handleRoutedRequest(ctx context.Context, payload string) {
	var req routedRequest
	if json.Unmarshal([]byte(payload), &req) != nil || req.From == "" || req.ID == "" {
		return
	}
	conn, ok := h.lookup(req.Tenant, req.User, req.Device)
	var resp routedResponse
	resp.ID = req.ID
	if !ok {
		resp.Error = errDeviceOffline.Error()
	} else {
		rctx, cancel := context.WithTimeout(ctx, deviceCallTimeout(req.Req))
		defer cancel()
		out, err := h.callConn(rctx, conn, req.Req)
		resp.Resp = out
		if err != nil {
			resp.Error = err.Error()
		}
	}
	raw, _ := json.Marshal(resp)
	_ = h.rdb.Publish(ctx, db.RedisKey("device:fs:resp:")+req.From, raw)
}

func (h *deviceHub) claimOwner(conn *deviceConn) {
	if h.rdb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := h.rdb.Set(ctx, deviceOwnerKey(conn.tenant, conn.user, conn.device), h.instanceID, deviceOwnerTTL).Err(); err != nil {
		slog.Warn("device fs owner claim failed", "error", err)
	}
}

func (h *deviceHub) refreshOwner(conn *deviceConn) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-conn.closed:
			return
		case <-ticker.C:
			h.claimOwner(conn)
		}
	}
}

func (h *deviceHub) releaseOwner(conn *deviceConn) {
	if h.rdb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	key := deviceOwnerKey(conn.tenant, conn.user, conn.device)
	if owner, err := h.rdb.Get(ctx, key).Result(); err == nil && owner == h.instanceID {
		_ = h.rdb.Del(ctx, key).Err()
	}
}

func deviceKey(tenant, user, device string) string {
	return tenant + "\x00" + user + "\x00" + device
}

func (h *deviceHub) register(conn *deviceConn) {
	key := deviceKey(conn.tenant, conn.user, conn.device)
	h.mu.Lock()
	old := h.conns[key]
	h.conns[key] = conn
	h.mu.Unlock()
	if old != nil && old != conn {
		slog.Info("device fs: replacing existing connection", "user", conn.user, "device", conn.device)
		old.close()
	}
	h.claimOwner(conn)
	go h.refreshOwner(conn)
}

func (h *deviceHub) unregister(conn *deviceConn) {
	key := deviceKey(conn.tenant, conn.user, conn.device)
	h.mu.Lock()
	current := h.conns[key] == conn
	if current {
		delete(h.conns, key)
	}
	h.mu.Unlock()
	conn.close()
	if current {
		h.releaseOwner(conn)
	}
}

func (h *deviceHub) lookup(tenant, user, device string) (*deviceConn, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.conns[deviceKey(tenant, user, device)]
	return c, ok
}

func (h *deviceHub) Online(tenant, user, device string) bool {
	_, ok := h.lookup(tenant, user, device)
	return ok
}

func newDeviceOpID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().Format("150405.000000")
	}
	return hex.EncodeToString(b[:])
}

func deviceCallTimeout(req deviceOpRequest) time.Duration {
	d := deviceOpTimeout
	if req.TimeoutMS > 0 {
		if want := time.Duration(req.TimeoutMS)*time.Millisecond + 2*time.Second; want > d {
			d = want
		}
	}
	return d
}

func (h *deviceHub) Call(ctx context.Context, tenant, user, device string, req deviceOpRequest) (deviceOpResponse, error) {
	if conn, ok := h.lookup(tenant, user, device); ok {
		return h.callConn(ctx, conn, req)
	}
	return h.callRemote(ctx, tenant, user, device, req)
}

func monitorDeviceTicketRevocation(conn *deviceConn, ticket deviceTicket) func() {
	if conn == nil || conn.ws == nil {
		return func() {}
	}
	entry := &wsAuthConnection{
		userID:       ticket.user,
		issuedAtUnix: ticket.issuedAt.Unix(),
		conn:         conn.ws,
	}
	wsAuthConnections.Store(entry, struct{}{})
	startWebSocketBlacklistWatcher()

	ctx, cancel := context.WithCancel(context.Background())
	issuedAt := ticket.issuedAt.Unix()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(wsAuthRevalidateInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				checkCtx, stop := context.WithTimeout(context.Background(), wsAuthCheckTimeout)
				revoked, err := tokenRevokedByEpoch(checkCtx, ticket.user, issuedAt, true)
				stop()
				if err != nil {
					slog.Warn("device fs revocation check failed (fail-close)",
						"device", ticket.device, "error", err)
					closeWebSocketForAuth(conn.ws)
					return
				}
				if revoked {
					slog.Warn("device fs connection closed: session revoked", "device", ticket.device)
					closeWebSocketForAuth(conn.ws)
					return
				}
			}
		}
	}()
	return func() {
		cancel()
		<-stopped
		wsAuthConnections.Delete(entry)
	}
}

func heartbeatDeviceConn(conn *deviceConn, interval, writeTimeout time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-conn.closed:
			return
		case <-ticker.C:
			if err := conn.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				slog.Info("device fs: heartbeat ping failed", "device", conn.device, "error", err)
				conn.close()
				return
			}
		}
	}
}

func (h *deviceHub) callConn(ctx context.Context, conn *deviceConn, req deviceOpRequest) (deviceOpResponse, error) {
	timing := h.timing()
	if req.ID == "" {
		req.ID = newDeviceOpID()
	}
	if req.MaxBytes <= 0 || req.MaxBytes > deviceReadMaxBytes {
		req.MaxBytes = deviceReadMaxBytes
	}
	ch := make(chan deviceOpResponse, 1)
	conn.pendMu.Lock()
	conn.pending[req.ID] = ch
	conn.pendMu.Unlock()
	defer func() {
		conn.pendMu.Lock()
		delete(conn.pending, req.ID)
		conn.pendMu.Unlock()
	}()

	conn.writeMu.Lock()
	_ = conn.ws.SetWriteDeadline(time.Now().Add(timing.writeTimeout))
	err := conn.ws.WriteJSON(req)
	conn.writeMu.Unlock()
	if err != nil {
		conn.close()
		return deviceOpResponse{}, errDeviceOffline
	}
	_ = conn.ws.SetReadDeadline(time.Now().Add(timing.readDeadline))

	timer := time.NewTimer(deviceCallTimeout(req))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return deviceOpResponse{}, ctx.Err()
	case <-timer.C:
		return deviceOpResponse{}, errors.New("device_fs_timeout")
	case <-conn.closed:
		return deviceOpResponse{}, errDeviceOffline
	case resp := <-ch:
		if !resp.OK {
			if resp.Error == "" {
				resp.Error = "device_fs_error"
			}
			if resp.Error == deviceDisconnectedMsg || resp.Error == errDeviceOffline.Error() {
				return resp, errDeviceOffline
			}
			return resp, errors.New(resp.Error)
		}
		return resp, nil
	}
}

func (h *deviceHub) callRemote(ctx context.Context, tenant, user, device string, req deviceOpRequest) (deviceOpResponse, error) {
	if h.rdb == nil || h.instanceID == "" {
		return deviceOpResponse{}, errDeviceOffline
	}
	owner, err := h.rdb.Get(ctx, deviceOwnerKey(tenant, user, device)).Result()
	if err != nil || owner == "" || owner == h.instanceID {
		return deviceOpResponse{}, errDeviceOffline
	}
	if req.ID == "" {
		req.ID = newDeviceOpID()
	}
	ch := make(chan routedResponse, 1)
	h.pendMu.Lock()
	h.pending[req.ID] = ch
	h.pendMu.Unlock()
	defer func() {
		h.pendMu.Lock()
		delete(h.pending, req.ID)
		h.pendMu.Unlock()
	}()

	payload, _ := json.Marshal(routedRequest{
		ID: req.ID, From: h.instanceID, Tenant: tenant, User: user, Device: device, Req: req,
	})
	if err := h.rdb.Publish(ctx, db.RedisKey("device:fs:req:")+owner, payload).Err(); err != nil {
		return deviceOpResponse{}, errDeviceOffline
	}
	timer := time.NewTimer(deviceCallTimeout(req))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return deviceOpResponse{}, ctx.Err()
	case <-timer.C:
		return deviceOpResponse{}, errors.New("device_fs_timeout")
	case resp := <-ch:
		if resp.Error != "" {
			return resp.Resp, errors.New(resp.Error)
		}
		return resp.Resp, nil
	}
}

var deviceFSUpgrader = websocket.Upgrader{
	ReadBufferSize:  8192,
	WriteBufferSize: 8192,
	CheckOrigin:     checkWebSocketOrigin,
}

func DeviceFSHandler(hub *deviceHub, tickets *deviceTicketStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "" {
			slog.Warn("device fs rejected a legacy query-token connection")
			JSON(w, http.StatusUnauthorized, APIResponse{
				Success: false, Code: CodeAuthRequired,
				Error: "token in query is no longer accepted; exchange a ticket via POST /v1/device-fs/ticket",
			})
			return
		}
		ticketValue := r.URL.Query().Get("ticket")
		if ticketValue == "" {
			JSON(w, http.StatusUnauthorized, APIResponse{
				Success: false, Code: CodeAuthRequired,
				Error: "ticket required",
			})
			return
		}
		ticket, ok := tickets.consume(ticketValue)
		if !ok {
			JSON(w, http.StatusUnauthorized, APIResponse{
				Success: false, Code: CodeAuthRequired,
				Error: "device ticket is invalid or expired",
			})
			return
		}
		deviceID := ticket.device
		claims := &auth.Claims{UserID: ticket.user}
		conn, err := deviceFSUpgrader.Upgrade(w, r, nil)
		if err != nil {
			slog.Warn("device fs upgrade failed", "error", err)
			return
		}
		dc := &deviceConn{
			tenant:  ticket.tenant,
			user:    claims.UserID,
			device:  deviceID,
			ws:      conn,
			pending: map[string]chan deviceOpResponse{},
			closed:  make(chan struct{}),
		}
		stopRevocation := monitorDeviceTicketRevocation(dc, ticket)
		defer stopRevocation()
		hub.register(dc)
		defer hub.unregister(dc)

		timing := hub.timing()
		conn.SetReadDeadline(time.Now().Add(timing.readDeadline))
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(timing.readDeadline))
		})
		go heartbeatDeviceConn(dc, timing.heartbeat, timing.writeTimeout)
		hello := deviceOpResponse{
			ID:       "hello",
			OK:       true,
			Protocol: deviceFSProtocolVersion,
		}
		dc.writeMu.Lock()
		_ = conn.SetWriteDeadline(time.Now().Add(timing.writeTimeout))
		_ = conn.WriteJSON(hello)
		dc.writeMu.Unlock()

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(timing.readDeadline))
			var resp deviceOpResponse
			if json.Unmarshal(data, &resp) != nil || resp.ID == "" {
				continue
			}
			dc.pendMu.Lock()
			ch := dc.pending[resp.ID]
			delete(dc.pending, resp.ID)
			dc.pendMu.Unlock()
			if ch != nil {
				ch <- resp
				close(ch)
			}
		}
	}
}
