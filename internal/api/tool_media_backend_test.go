package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

func TestMediaToolStoreWritesAsset(t *testing.T) {
	root := t.TempDir()
	store := &mediaToolStore{root: root}
	result, err := store.Create(context.Background(), "note.txt", []byte("hello"), "text/plain")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if result["path"] != ".chiron/media/note.txt" {
		t.Fatalf("path = %v", result["path"])
	}
	data, err := os.ReadFile(filepath.Join(root, ".chiron", "media", "note.txt"))
	if err != nil {
		t.Fatalf("读回资产：%v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("内容 = %q", data)
	}
	if result["size"] != 5 {
		t.Fatalf("size = %v", result["size"])
	}

	// 同名再写一次不能覆盖。
	second, err := store.Create(context.Background(), "note.txt", []byte("again"), "text/plain")
	if err != nil {
		t.Fatalf("Create second: %v", err)
	}
	if second["name"] == "note.txt" {
		t.Fatalf("重名应当改名：%v", second["name"])
	}
}

type mediaCaptureChat struct {
	request gateway.ChatRequest
	content string
}

func (c *mediaCaptureChat) Chat(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
	c.request = req
	if c.content == "" {
		return gateway.ChatResponse{Content: "一张图片"}
	}
	return gateway.ChatResponse{Content: c.content}
}

func TestVisionBackendBuildsMultimodalRequest(t *testing.T) {
	chat := &mediaCaptureChat{}
	backend := visionBackend(chat, "gpt-4o")
	text, err := backend(context.Background(), "data:image/png;base64,AAAA", "这是什么？", "high")
	if err != nil {
		t.Fatalf("vision: %v", err)
	}
	if text != "一张图片" {
		t.Fatalf("text = %q", text)
	}
	if chat.request.Model != "gpt-4o" {
		t.Fatalf("model = %q", chat.request.Model)
	}
	if len(chat.request.Messages) != 1 {
		t.Fatalf("messages = %d", len(chat.request.Messages))
	}
	message, _ := chat.request.Messages[0].(map[string]any)
	blocks, _ := message["content"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("content blocks = %d", len(blocks))
	}
	imageBlock, _ := blocks[1].(map[string]any)
	if imageBlock["type"] != "image_url" {
		t.Fatalf("image block = %+v", imageBlock)
	}
	imageURL, _ := imageBlock["image_url"].(map[string]any)
	if imageURL["detail"] != "high" || imageURL["url"] != "data:image/png;base64,AAAA" {
		t.Fatalf("image_url = %+v", imageURL)
	}
}

func TestHTTPMediaBackendNotConfigured(t *testing.T) {
	t.Setenv("CHIRON_MEDIA_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("LLM_API_KEY", "")
	config := newMediaHTTPConfig(t.TempDir())

	if _, err := config.Transcribe(context.Background(), "a.mp3", "", ""); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("Transcribe err = %v", err)
	}
	if _, err := config.Speech(context.Background(), "hi", "", "mp3", 1); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("Speech err = %v", err)
	}
	if _, err := config.ImageGen(context.Background(), "cat", "", 1024, 1024); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("ImageGen err = %v", err)
	}
}

func TestHTTPMediaBackendTranscribe(t *testing.T) {
	var sawModel, sawFile bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/audio.mp3":
			_, _ = w.Write([]byte("fake-audio"))
		case "/audio/transcriptions":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("multipart: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			sawModel = r.FormValue("model") == "gpt-4o-mini-transcribe"
			if file, _, err := r.FormFile("file"); err == nil {
				content, _ := io.ReadAll(file)
				sawFile = string(content) == "fake-audio"
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"text":"你好"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	t.Setenv("CHIRON_MEDIA_API_KEY", "test-key")
	t.Setenv("CHIRON_MEDIA_BASE_URL", server.URL)
	config := newMediaHTTPConfig(t.TempDir())
	text, err := config.Transcribe(context.Background(), server.URL+"/audio.mp3", "zh", "标点")
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if text != "你好" {
		t.Fatalf("text = %q", text)
	}
	if !sawModel || !sawFile {
		t.Fatalf("model=%v file=%v", sawModel, sawFile)
	}
}

func TestHTTPMediaBackendSpeechAndImage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/audio/speech":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if payload["input"] != "读出来" {
				t.Errorf("input = %v", payload["input"])
			}
			_, _ = w.Write([]byte("fake-speech"))
		case "/images/generations":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if payload["size"] != "512x512" {
				t.Errorf("size = %v", payload["size"])
			}
			_, _ = w.Write([]byte(`{"data":[{"b64_json":"aGk="}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	t.Setenv("CHIRON_MEDIA_API_KEY", "test-key")
	t.Setenv("CHIRON_MEDIA_BASE_URL", server.URL)
	config := newMediaHTTPConfig(t.TempDir())

	speech, err := config.Speech(context.Background(), "读出来", "", "mp3", 1)
	if err != nil {
		t.Fatalf("Speech: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(speech["data_base64"].(string))
	if err != nil || string(decoded) != "fake-speech" {
		t.Fatalf("speech decoded = %q err=%v", decoded, err)
	}
	if speech["mime"] != "audio/mpeg" {
		t.Fatalf("mime = %v", speech["mime"])
	}

	image, err := config.ImageGen(context.Background(), "画一只猫", "", 512, 512)
	if err != nil {
		t.Fatalf("ImageGen: %v", err)
	}
	if image["data_base64"] != "aGk=" {
		t.Fatalf("image = %+v", image)
	}
}

func TestVideoAnalyzeBackendGuards(t *testing.T) {
	if _, err := videoAnalyzeBackend(nil)(context.Background(), "a.mp4", "描述"); err == nil || !strings.Contains(err.Error(), "vision") {
		t.Fatalf("缺少视觉后端时应报错：%v", err)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		_, err := videoAnalyzeBackend(func(context.Context, string, string, string) (string, error) {
			return "帧", nil
		})(context.Background(), "a.mp4", "描述")
		if err == nil || !strings.Contains(err.Error(), "ffmpeg") {
			t.Fatalf("缺少 ffmpeg 时应报错：%v", err)
		}
	}
}
