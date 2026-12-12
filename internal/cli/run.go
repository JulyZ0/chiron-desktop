package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	ExitOK      = 0
	ExitFail    = 1
	ExitBlocked = 2
	ExitTimeout = 3
	ExitBudget  = 4
)

type OnApproval string

const (
	OnApprovalFail    OnApproval = "fail"
	OnApprovalApprove OnApproval = "approve"
	OnApprovalDeny    OnApproval = "deny"
)

type OnAsk string

const (
	OnAskFail    OnAsk = "fail"
	OnAskDefault OnAsk = "default"
)

const defaultAskAnswer = "yes"

const (
	thinkingOpen  = "[thinking]"
	thinkingClose = "[/thinking]"

	defaultTimeout = 600 * time.Second

	maxEventBytes = 8 << 20
)

type RunOptions struct {
	Addr       string
	APIKey     string
	SessionID  string
	Message    string
	JSON       bool
	Timeout    time.Duration
	OnApproval OnApproval
	OnAsk      OnAsk
	ClientID   string
}

type Runner struct {
	HTTP *http.Client
	Out  io.Writer
	Err  io.Writer
}

func NewRunner() *Runner {
	return &Runner{HTTP: &http.Client{}, Out: os.Stdout, Err: os.Stderr}
}

func ValidateStrategies(a OnApproval, q OnAsk) error {
	switch a {
	case OnApprovalFail, OnApprovalApprove, OnApprovalDeny:
	default:
		return fmt.Errorf("invalid --on-approval %q (want fail|approve|deny)", a)
	}
	switch q {
	case OnAskFail, OnAskDefault:
	default:
		return fmt.Errorf("invalid --on-ask %q (want fail|default)", q)
	}
	return nil
}

func (r *Runner) client() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return http.DefaultClient
}

func (r *Runner) out() io.Writer {
	if r.Out != nil {
		return r.Out
	}
	return os.Stdout
}

func (r *Runner) errw() io.Writer {
	if r.Err != nil {
		return r.Err
	}
	return os.Stderr
}

type runState struct {
	text        strings.Builder
	blocked     bool
	blockReason string
	sawDone     bool
}

func (r *Runner) Run(ctx context.Context, opts RunOptions) int {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	stream, err := r.openStream(ctx, opts)
	if err != nil {
		_, _ = fmt.Fprintf(r.errw(), "error: cannot open event stream: %v\n", err)
		return ExitFail
	}
	defer func() { _ = stream.Body.Close() }()

	if err := r.submit(ctx, opts); err != nil {
		_, _ = fmt.Fprintf(r.errw(), "error: submit failed: %v\n", err)
		return ExitFail
	}

	st := &runState{}
	scanner := bufio.NewScanner(stream.Body)
	scanner.Buffer(make([]byte, 64*1024), maxEventBytes)
	for scanner.Scan() {
		raw, ok := sseDataLine(scanner.Text())
		if !ok {
			continue
		}
		if opts.JSON {
			_, _ = fmt.Fprintln(r.out(), raw)
		}
		if code, done := r.handleEvent(ctx, opts, st, raw); done {
			if !opts.JSON && code == ExitOK {
				r.writeFinalText(st)
			}
			return code
		}
	}

	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			_, _ = fmt.Fprintf(r.errw(), "error: timed out after %s waiting for the run to finish\n", opts.Timeout)
			return ExitTimeout
		}
		_, _ = fmt.Fprintln(r.errw(), "error: run cancelled")
		return ExitFail
	}
	if err := scanner.Err(); err != nil {
		_, _ = fmt.Fprintf(r.errw(), "error: event stream error: %v\n", err)
		return ExitFail
	}
	if st.blocked {
		return ExitBlocked
	}
	if st.sawDone {
		if !opts.JSON {
			r.writeFinalText(st)
		}
		return ExitOK
	}
	_, _ = fmt.Fprintln(r.errw(), "error: event stream ended before a terminal event")
	return ExitFail
}

type envelope struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data"`
	SessionID string          `json:"session_id"`
}

type engineEvent struct {
	Type         string `json:"type"`
	Content      string `json:"content"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	Arguments    string `json:"arguments"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	Model        string `json:"model"`
}

func (r *Runner) handleEvent(ctx context.Context, opts RunOptions, st *runState, raw string) (int, bool) {
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return ExitOK, false
	}
	var data engineEvent
	_ = json.Unmarshal(env.Data, &data)

	switch env.Type {
	case "text":
		st.text.WriteString(data.Content)
		return ExitOK, false

	case "guardrail_blocked":
		st.blocked = true
		st.blockReason = strings.TrimSpace(data.Content)
		_, _ = fmt.Fprintf(r.errw(), "blocked by guardrail: %s\n", st.blockReason)
		return ExitOK, false

	case "approval":
		return r.handleApproval(ctx, opts, st, data)

	case "ask":
		return r.handleAsk(ctx, opts, st, data)

	case "error":
		msg := strings.TrimSpace(data.Content)
		if strings.HasPrefix(msg, "budget_exceeded:") {
			_, _ = fmt.Fprintf(r.errw(), "budget exceeded: %s\n", strings.TrimPrefix(msg, "budget_exceeded:"))
			return ExitBudget, true
		}
		_, _ = fmt.Fprintf(r.errw(), "engine error: %s\n", msg)
		return ExitFail, true

	case "done":
		st.sawDone = true
		return ExitOK, false

	case "turn_done":
		if st.blocked {
			return ExitBlocked, true
		}
		return ExitOK, true

	default:
		return ExitOK, false
	}
}

func (r *Runner) handleApproval(ctx context.Context, opts RunOptions, st *runState, data engineEvent) (int, bool) {
	switch opts.OnApproval {
	case OnApprovalApprove, OnApprovalDeny:
		approved := opts.OnApproval == OnApprovalApprove
		err := r.postJSON(ctx, opts, "/v1/agent/approval", map[string]any{
			"session_id":   opts.SessionID,
			"tool_call_id": data.ID,
			"approved":     approved,
		})
		if err != nil {
			_, _ = fmt.Fprintf(r.errw(), "error: failed to send approval for tool %q: %v\n", data.Name, err)
			return ExitFail, true
		}
		return ExitOK, false

	default:
		st.blocked = true
		st.blockReason = fmt.Sprintf("tool %q requires approval", data.Name)
		_, _ = fmt.Fprintf(r.errw(),
			"blocked: tool %q requires approval (tool_call_id=%s); "+
				"re-run with --on-approval approve|deny to decide automatically\n",
			data.Name, data.ID)
		return ExitBlocked, true
	}
}

func (r *Runner) handleAsk(ctx context.Context, opts RunOptions, st *runState, data engineEvent) (int, bool) {
	if opts.OnAsk == OnAskDefault {
		err := r.postJSON(ctx, opts, "/v1/agent/answer", map[string]any{
			"session_id":   opts.SessionID,
			"tool_call_id": data.ID,
			"answer":       defaultAskAnswer,
		})
		if err != nil {
			_, _ = fmt.Fprintf(r.errw(), "error: failed to answer ask_user: %v\n", err)
			return ExitFail, true
		}
		return ExitOK, false
	}
	st.blocked = true
	st.blockReason = "agent asked a question"
	_, _ = fmt.Fprintf(r.errw(),
		"blocked: agent asked %q; a non-interactive run cannot answer "+
			"(use --on-ask default to answer automatically)\n", strings.TrimSpace(data.Content))
	return ExitBlocked, true
}

func (r *Runner) openStream(ctx context.Context, opts RunOptions) (*http.Response, error) {
	u, err := url.Parse(strings.TrimRight(opts.Addr, "/") + "/events")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("session_id", opts.SessionID)
	cid := opts.ClientID
	if cid == "" {
		cid = fmt.Sprintf("chiron-cli-%d", os.Getpid())
	}
	q.Set("client_id", cid)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	r.setAuth(req, opts)

	resp, err := r.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("event stream returned status %d: %s",
			resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp, nil
}

func (r *Runner) submit(ctx context.Context, opts RunOptions) error {
	return r.postJSON(ctx, opts, "/submit", map[string]any{
		"session_id": opts.SessionID,
		"content":    opts.Message,
	})
}

func (r *Runner) postJSON(ctx context.Context, opts RunOptions, path string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(opts.Addr, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	r.setAuth(req, opts)

	resp, err := r.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("%s returned status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (r *Runner) setAuth(req *http.Request, opts RunOptions) {
	if opts.APIKey != "" {
		req.Header.Set("X-API-Key", opts.APIKey)
	}
}

func (r *Runner) writeFinalText(st *runState) {
	text := strings.TrimSpace(stripThinking(st.text.String()))
	if text != "" {
		_, _ = fmt.Fprintln(r.out(), text)
	}
}

func sseDataLine(line string) (string, bool) {
	if !strings.HasPrefix(line, "data:") {
		return "", false
	}
	raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if raw == "" || raw[0] != '{' {
		return "", false
	}
	return raw, true
}

func stripThinking(text string) string {
	if !strings.Contains(text, thinkingOpen) {
		return text
	}
	var b strings.Builder
	depth := 0
	for i := 0; i < len(text); {
		switch {
		case strings.HasPrefix(text[i:], thinkingOpen):
			depth++
			i += len(thinkingOpen)
		case strings.HasPrefix(text[i:], thinkingClose):
			if depth > 0 {
				depth--
			}
			i += len(thinkingClose)
		default:
			if depth == 0 {
				b.WriteByte(text[i])
			}
			i++
		}
	}
	return b.String()
}
