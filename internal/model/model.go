package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Session struct {
	ID              string    `json:"id"`
	UserID          string    `json:"user_id"`
	Title           string    `json:"title"`
	Pinned          bool      `json:"pinned"`
	Tag             string    `json:"tag,omitempty"`
	Alias           string    `json:"alias,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	ParentSessionID string    `json:"parent_session_id,omitempty"`
	BranchFromSeq   int       `json:"branch_from_seq,omitempty"`
}

type ConversationShare struct {
	ID         string     `json:"id"`
	SessionID  string     `json:"session_id"`
	UserID     string     `json:"user_id"`
	Title      string     `json:"title"`
	MessageIDs []string   `json:"message_ids"`
	CreatedAt  time.Time  `json:"created_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

type Message struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	ToolCalls string    `json:"tool_calls,omitempty"`
	TurnID    string    `json:"turn_id,omitempty"`
	Source    string    `json:"source,omitempty"`
	Origin    string    `json:"origin,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type ToolCall struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id"`
	MessageID string    `json:"message_id"`
	ToolName  string    `json:"tool_name"`
	Input     string    `json:"input"`
	Output    string    `json:"output"`
	IsError   bool      `json:"is_error"`
	Duration  int64     `json:"duration_ms"`
	CreatedAt time.Time `json:"created_at"`

	OutputBytes     int  `json:"output_bytes,omitempty"`
	OutputTruncated bool `json:"output_truncated,omitempty"`
}

type Task struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	Type      string    `json:"type"`
	Status    string    `json:"status"`
	Payload   string    `json:"payload"`
	Result    string    `json:"result"`
	Error     string    `json:"error,omitempty"`
	Retries   int       `json:"retries"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type MemoryItem struct {
	ID        string                 `json:"id"`
	Type      string                 `json:"type"`
	Content   string                 `json:"content"`
	Metadata  map[string]interface{} `json:"metadata,omitempty"`
	CreatedAt time.Time              `json:"created_at"`
}

type WorkingMemory struct {
	mu        sync.RWMutex
	sessionID string
	task      string
	items     []MemoryItem
	state     map[string]interface{}
}

func NewWorkingMemory(sessionID, task string) *WorkingMemory {
	return &WorkingMemory{
		sessionID: sessionID,
		task:      task,
		items:     make([]MemoryItem, 0),
		state:     make(map[string]interface{}),
	}
}

func (wm *WorkingMemory) Add(itemType, content string, metadata map[string]interface{}) *MemoryItem {
	wm.mu.Lock()
	defer wm.mu.Unlock()
	item := MemoryItem{
		ID:        fmt.Sprintf("mem_%d", time.Now().UnixNano()),
		Type:      itemType,
		Content:   content,
		Metadata:  metadata,
		CreatedAt: time.Now(),
	}
	wm.items = append(wm.items, item)
	return &item
}

func (wm *WorkingMemory) AddThought(thought string) { wm.Add("thought", thought, nil) }

func (wm *WorkingMemory) AddObservation(toolName, output string, success bool) {
	wm.Add("observation", output, map[string]interface{}{"tool": toolName, "success": success})
}

func (wm *WorkingMemory) GetRecent(n int) []MemoryItem {
	wm.mu.RLock()
	defer wm.mu.RUnlock()
	if n <= 0 || n >= len(wm.items) {
		result := make([]MemoryItem, len(wm.items))
		copy(result, wm.items)
		return result
	}
	result := make([]MemoryItem, n)
	copy(result, wm.items[len(wm.items)-n:])
	return result
}

func (wm *WorkingMemory) SetState(key string, value interface{}) {
	wm.mu.Lock()
	defer wm.mu.Unlock()
	wm.state[key] = value
}

func (wm *WorkingMemory) GetState(key string) interface{} {
	wm.mu.RLock()
	defer wm.mu.RUnlock()
	return wm.state[key]
}

func (wm *WorkingMemory) Summarize() string {
	wm.mu.RLock()
	defer wm.mu.RUnlock()
	var parts []string
	parts = append(parts, fmt.Sprintf("Task: %s", wm.task))
	parts = append(parts, fmt.Sprintf("Steps taken: %d", len(wm.items)))
	recent := wm.items
	if len(recent) > 3 {
		recent = recent[len(recent)-3:]
	}
	for _, item := range recent {
		content := item.Content
		if len(content) > 200 {
			content = content[:200] + "..."
		}
		parts = append(parts, fmt.Sprintf("[%s] %s", item.Type, content))
	}
	if len(wm.state) > 0 {
		stateJSON, _ := json.Marshal(wm.state)
		parts = append(parts, fmt.Sprintf("State: %s", string(stateJSON)))
	}
	return strings.Join(parts, "\n")
}
