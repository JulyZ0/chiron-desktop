package api

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
)

type auditLogTask struct {
	ctx        context.Context
	userID     string
	tenantID   int16
	method     string
	path       string
	remoteAddr string
	status     int
}

var (
	auditLogCh   = make(chan auditLogTask, 4096)
	auditLogOnce sync.Once
	auditLogWG   sync.WaitGroup
)

func StartAuditLogWorker(ctx context.Context) {
	auditLogOnce.Do(func() {
		const workerCount = 4
		for i := 0; i < workerCount; i++ {
			auditLogWG.Add(1)
			go func(id int) {
				defer auditLogWG.Done()
				slog.Debug("audit log worker started", "id", id)
				for {
					select {
					case <-ctx.Done():
						return
					case task := <-auditLogCh:
						writeAuditTask(task)
					}
				}
			}(i)
		}
	})
}

func writeAuditTask(task auditLogTask) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(task.ctx), 3*time.Second)
	defer cancel()
	meta := map[string]interface{}{
		"status": task.status,
		"method": task.method,
		"path":   task.path,
	}
	db.AuditLog(ctx, task.userID, task.tenantID, task.method, task.path, "", task.remoteAddr, meta)
}

func DrainAuditLogs(ctx context.Context) {
	workersDone := make(chan struct{})
	go func() {
		auditLogWG.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-ctx.Done():
		slog.Warn("audit log workers did not stop before shutdown deadline", "buffered", len(auditLogCh))
		return
	}

	drained := 0
	for {
		select {
		case task := <-auditLogCh:
			writeAuditTask(task)
			drained++
		case <-ctx.Done():
			slog.Warn("audit log drain incomplete: entries will be lost", "drained", drained, "remaining", len(auditLogCh))
			return
		default:
			if drained > 0 {
				slog.Info("audit log drain complete", "entries", drained)
			}
			return
		}
	}
}

type responseWriter struct {
	http.ResponseWriter
	status  int
	bytes   int
	flusher http.Flusher
}

type jwtBlacklistEntry struct {
	blacklisted bool
	checkedAt   time.Time
}

var jwtBlacklistCache sync.Map

const (
	jwtBlacklistHitTTL  = 15 * time.Minute
	jwtBlacklistMissTTL = 30 * time.Second
)

func checkJWTBlacklisted(ctx context.Context, jti string) (bool, error) {
	if v, ok := jwtBlacklistCache.Load(jti); ok {
		e := v.(jwtBlacklistEntry)
		ttl := jwtBlacklistMissTTL
		if e.blacklisted {
			ttl = jwtBlacklistHitTTL
		}
		if time.Since(e.checkedAt) < ttl {
			return e.blacklisted, nil
		}
	}
	if db.Redis == nil {
		return false, errors.New("jwt blacklist store unavailable (redis not configured)")
	}
	n, err := db.Redis.Exists(ctx, db.RedisKey("jwt:blacklist:")+jti).Result()
	if err != nil {
		return false, err
	}
	jwtBlacklistCache.Store(jti, jwtBlacklistEntry{blacklisted: n > 0, checkedAt: time.Now()})
	return n > 0, nil
}

func markJWTBlacklisted(jti string) {
	if jti == "" {
		return
	}
	jwtBlacklistCache.Store(jti, jwtBlacklistEntry{blacklisted: true, checkedAt: time.Now()})
}

func StartBlacklistCleaner(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				expired := 0
				cutoff := time.Now().Add(-1 * time.Hour)
				jwtBlacklistCache.Range(func(key, value any) bool {
					e := value.(jwtBlacklistEntry)
					if e.checkedAt.Before(cutoff) {
						jwtBlacklistCache.Delete(key)
						expired++
					}
					return true
				})
				if expired > 0 {
					slog.Debug("cleaned expired JWT blacklist cache entries", "count", expired)
				}
			}
		}
	}()
}

func StartBlacklistPubSub(ctx context.Context) {
	if db.Redis == nil {
		slog.Warn("Redis not available, JWT blacklist cross-instance sync disabled")
		return
	}

	go func() {
		pubsub := db.Redis.Subscribe(ctx, authRevocationChannel())
		defer pubsub.Close()

		ch := pubsub.Channel()
		slog.Info("JWT blacklist Pub/Sub listener started")

		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					slog.Warn("JWT blacklist Pub/Sub channel closed")
					return
				}
				handleWebSocketBlacklistEvent(msg.Payload)
			}
		}
	}()
}

func broadcastBlacklistSync(jti string) {
	if db.Redis == nil || jti == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := db.Redis.Publish(ctx, authRevocationChannel(), jti).Err(); err != nil {
		slog.Warn("failed to broadcast JWT blacklist sync", "jti", jti, "error", err)
	}
}

func (rw *responseWriter) WriteHeader(status int) {
	rw.status = status
	rw.ResponseWriter.WriteHeader(status)
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	n, err := rw.ResponseWriter.Write(b)
	rw.bytes += n
	return n, err
}

func (rw *responseWriter) Flush() {
	if rw.flusher != nil {
		rw.flusher.Flush()
	}
}

func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := rw.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, fmt.Errorf("underlying ResponseWriter does not support hijacking")
}

func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

const uploadReadDeadline = 30 * time.Minute

func extendUploadReadDeadline(w http.ResponseWriter) {
	if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadReadDeadline)); err != nil {
		slog.Debug("extend upload read deadline unsupported", "error", err)
	}
}

func LoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var flusher http.Flusher
		if f, ok := w.(http.Flusher); ok {
			flusher = f
		}
		rw := &responseWriter{ResponseWriter: w, status: http.StatusOK, flusher: flusher}

		next.ServeHTTP(rw, r)

		slog.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rw.status,
			"bytes", rw.bytes,
			"duration", time.Since(start).String(),
			"ip", r.RemoteAddr,
			"trace_id", GetTraceID(r.Context()),
		)

		if r.Method != "GET" && r.Method != "OPTIONS" && rw.status < 500 {
			claims := auth.GetClaims(r.Context())
			if claims != nil {
				select {
				case auditLogCh <- auditLogTask{
					ctx:        r.Context(),
					userID:     claims.UserID,
					tenantID:   claims.TenantID,
					method:     r.Method,
					path:       r.URL.Path,
					remoteAddr: r.RemoteAddr,
					status:     rw.status,
				}:
				default:
					slog.Warn("audit log channel full, dropping entry",
						"path", r.URL.Path, "method", r.Method)
				}
			}
		}
	})
}

func TracingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, span := monitor.StartSpan(r.Context(), r.Method+" "+r.URL.Path, "server")
		span.SetTag("http.method", r.Method)
		span.SetTag("http.path", r.URL.Path)
		span.SetTag("http.remote_addr", r.RemoteAddr)
		ctx = context.WithValue(ctx, traceIDKey, span.TraceID.String())
		defer span.End()

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type traceIDKeyType struct{}

var traceIDKey = traceIDKeyType{}

func GetTraceID(ctx context.Context) string {
	if v, ok := ctx.Value(traceIDKey).(string); ok {
		return v
	}
	return ""
}

func RecoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				slog.Error("panic recovered", "panic", rec, "path", r.URL.Path)
				InternalError(w, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func CORSMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			allowed := false
			if origin != "" && corsOriginAllowed(origin) {
				allowed = true
			}
			if allowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type,Authorization,X-API-Key,X-Share-Password")
			w.Header().Set("Access-Control-Max-Age", "86400")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func SecurityHeadersMiddleware(next http.Handler) http.Handler {
	cspConnectSrc := strings.TrimSpace(os.Getenv("CSP_CONNECT_SRC"))
	if cspConnectSrc == "" {
		cspConnectSrc = "'self'"
	}
	csp := "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob:; connect-src " + cspConnectSrc + "; " +
		"font-src 'self' https://fonts.gstatic.com; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-XSS-Protection", "1; mode=block")
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		next.ServeHTTP(w, r)
	})
}

func AuthMiddleware(a *auth.Authenticator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tokenStr := ""

			if c, err := r.Cookie("chiron_token"); err == nil && c.Value != "" {
				tokenStr = c.Value
			}

			apiKeyStr := ""
			if tokenStr == "" {
				if ah := r.Header.Get("Authorization"); ah != "" {
					if strings.HasPrefix(ah, "Bearer ") {
						bearer := strings.TrimPrefix(ah, "Bearer ")
						if strings.HasPrefix(bearer, apiKeyPrefix) {
							apiKeyStr = bearer
						} else {
							tokenStr = bearer
						}
					}
				}
			}

			if tokenStr == "" && apiKeyStr == "" {
				apiKeyStr = r.Header.Get("X-API-Key")
			}

			if tokenStr == "" && apiKeyStr != "" {
				if key := apiKeyStr; key != "" {
					var keyID, userID, role, tenantID string
					var keyIssuedAt int64
					keyHash := sha256.Sum256([]byte(key))
					err := db.GlobalDBManager.QueryRow(r.Context(),
						apiKeyAuthQuery,
						hex.EncodeToString(keyHash[:])).Scan(&keyID, &userID, &role, &tenantID, &keyIssuedAt)
					if err == nil {
						if tenantID == "" {
							slog.Warn("API key bound to user with null tenant_id, rejecting",
								"user_id", userID)
							Unauthorized(w, "user has no tenant binding; contact admin")
							return
						}
						epoch, epochErr := sessionEpoch(r.Context(), userID)
						if epochErr != nil {
							slog.Warn("session epoch check failed for api key (fail-close)",
								"user_id", userID, "error", epochErr)
							Unauthorized(w, "authentication service unavailable")
							return
						}
						if epoch > 0 && epoch > keyIssuedAt {
							Unauthorized(w, "api key has been revoked")
							return
						}
						claims := &auth.Claims{
							UserID:   userID,
							Role:     role,
							TenantID: parseTenantID(tenantID),
							Perms:    auth.APIKeyPermissions(role),
							APIKey:   true,
						}
						ctx := auth.WithClaims(r.Context(), claims)
						markAPIKeyUsed(keyID)
						next.ServeHTTP(w, r.WithContext(withTenantCtx(ctx, claims)))
						return
					}
					Unauthorized(w, "invalid API key")
					return
				}
			}

			if tokenStr == "" {
				Unauthorized(w, "missing authorization")
				return
			}

			claims, err := a.ValidateToken(tokenStr)
			if err != nil {
				Unauthorized(w, "invalid or expired token")
				return
			}

			if revocation := evaluateSessionRevocation(r.Context(), claims, r.URL.Path); revocation != nil {
				if revocation.cause != nil {
					slog.Warn("session revocation check failed (fail-close)",
						"path", r.URL.Path, "error", revocation.cause)
				}
				if revocation.code != "" {
					JSONWithCode(w, revocation.status, revocation.code, nil, revocation.message)
					return
				}
				Unauthorized(w, revocation.message)
				return
			}

			ctx := auth.WithClaims(r.Context(), claims)
			next.ServeHTTP(w, r.WithContext(withTenantCtx(ctx, claims)))
		})
	}
}

func allowBeforePasswordChange(path string) bool {
	switch path {
	case "/v1/auth/password",
		"/v1/auth/logout",
		"/v1/auth/profile",
		"/v1/auth/session",
		"/v1/auth/refresh":
		return true
	default:
		return false
	}
}

func RequirePermission(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := auth.GetClaims(r.Context())
			if !auth.HasPermission(claims, perm) {
				Forbidden(w, "insufficient permissions")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func RequirePlatformOwner(perm string) func(http.Handler) http.Handler {
	permMW := RequirePermission(perm)
	return func(next http.Handler) http.Handler {
		return permMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !isPlatformOwner(auth.GetClaims(r.Context())) {
				Forbidden(w, "platform owner only")
				return
			}
			next.ServeHTTP(w, r)
		}))
	}
}

type RateLimiter struct {
	mu       sync.Mutex
	visitors map[string]*visitor
	rpm      int
	stopCh   chan struct{}
}

type visitor struct {
	count   int
	resetAt time.Time
}

func NewRateLimiter(rpm int) *RateLimiter {
	return &RateLimiter{
		visitors: make(map[string]*visitor),
		rpm:      rpm,
		stopCh:   make(chan struct{}),
	}
}

func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := r.RemoteAddr
		if idx := strings.LastIndex(ip, ":"); idx >= 0 {
			ip = ip[:idx]
		}

		rl.mu.Lock()
		v, exists := rl.visitors[ip]
		now := time.Now()

		if !exists || now.After(v.resetAt) {
			rl.visitors[ip] = &visitor{count: 1, resetAt: now.Add(1 * time.Minute)}
			rl.mu.Unlock()
			next.ServeHTTP(w, r)
			return
		}

		if v.count >= rl.rpm {
			wait := int(math.Ceil(time.Until(v.resetAt).Seconds()))
			rl.mu.Unlock()
			TooManyRequestsAfterSeconds(w, wait)
			return
		}

		v.count++
		rl.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

func (rl *RateLimiter) CleanupVisitors(interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("rate limiter cleanup panic", "panic", r)
			}
		}()
		for {
			select {
			case <-ticker.C:
				rl.mu.Lock()
				now := time.Now()
				for ip, v := range rl.visitors {
					if now.After(v.resetAt) {
						delete(rl.visitors, ip)
					}
				}
				rl.mu.Unlock()
			case <-rl.stopCh:
				return
			}
		}
	}()
}

func (rl *RateLimiter) Stop() {
	close(rl.stopCh)
}

func MonitoringMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		monitor.IncRequests()
		start := time.Now()
		class := routeClassOf(r.URL.Path)
		sw := &monitorStatusWriter{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			monitor.DecRequests()
			d := time.Since(start)
			monitor.RequestHistogram.Record(d)
			monitor.RequestWindowStats.RecordClass(class, d, sw.status)
		}()
		defer func() {
			if rec := recover(); rec != nil {
				sw.status = http.StatusInternalServerError
				panic(rec)
			}
		}()
		next.ServeHTTP(sw, r)
	})
}

type monitorStatusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *monitorStatusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *monitorStatusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

func (w *monitorStatusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *monitorStatusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, fmt.Errorf("underlying ResponseWriter does not support hijacking")
}

func (w *monitorStatusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
