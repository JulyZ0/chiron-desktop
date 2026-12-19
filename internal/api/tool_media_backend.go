package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	endpoints "github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// mediaToolStore 把生成/上传的媒体写到工作区，供 media_create 使用。
//
// 不走 HTTP 媒体库：工具只要求「内容可被后续工具和用户取走」，
// 文件落盘 + 相对路径就是最直接的契约；媒体库的入库由前端完成。
type mediaToolStore struct {
	root string
}

// Create 写入 `<root>/.chiron/media/<name>`，重名时追加纳秒后缀。
func (s *mediaToolStore) Create(ctx context.Context, name string, data []byte, mime string) (map[string]any, error) {
	if s == nil || strings.TrimSpace(s.root) == "" {
		return nil, errors.New("media store has no workspace root")
	}
	safeName := mediaSafeName(name)
	if safeName == "" {
		safeName = "asset-" + time.Now().Format("20060102-150405")
	}
	dir := filepath.Join(s.root, ".chiron", "media")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("prepare media dir: %w", err)
	}
	target := filepath.Join(dir, safeName)
	if _, err := os.Stat(target); err == nil {
		ext := filepath.Ext(safeName)
		base := strings.TrimSuffix(safeName, ext)
		safeName = fmt.Sprintf("%s-%d%s", base, time.Now().UnixNano(), ext)
		target = filepath.Join(dir, safeName)
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return nil, fmt.Errorf("write media: %w", err)
	}
	rel := filepath.ToSlash(filepath.Join(".chiron", "media", safeName))
	return map[string]any{
		"asset_id":   "local:" + safeName,
		"name":       safeName,
		"path":       rel,
		"mime":       mime,
		"size":       len(data),
		"asset_type": tools.InferAssetType(mime, safeName),
	}, nil
}

// mediaSafeName 保留扩展名地清洗文件名。
//
// tools.SanitizeFilename 面向「从 prompt 生成文件名」，会去掉点号；
// 媒体资产依赖扩展名判断类型，所以拆开清洗再拼回去。
func mediaSafeName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	ext := strings.ToLower(filepath.Ext(base))
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	stem = tools.SanitizeFilename(stem)
	if stem == "" {
		stem = "asset-" + time.Now().Format("20060102-150405")
	}
	if ext == "" || len(ext) > 10 || !safeMediaExt(ext) {
		return stem
	}
	return stem + ext
}

// safeMediaExt 只允许字母、数字和点，避免路径注入。
func safeMediaExt(ext string) bool {
	for _, char := range ext {
		if char == '.' {
			continue
		}
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') {
			return false
		}
	}
	return true
}

// visionBackend 用现有对话网关发一条多模态消息。
//
// 不需要单独的视觉配置：网关的 ChatMessage.Content 本来就支持
// []any 消息块，模型是否看得懂图片由用户选择的路由决定。
func visionBackend(chat llm.ChatCaller, model string) func(ctx context.Context, imageURL, prompt, detail string) (string, error) {
	return func(ctx context.Context, imageURL, prompt, detail string) (string, error) {
		if chat == nil {
			return "", errors.New("vision backend is not configured")
		}
		if detail == "" {
			detail = "auto"
		}
		if strings.TrimSpace(prompt) == "" {
			prompt = "描述这张图片的内容、文字与关键信息。"
		}
		response := chat.Chat(ctx, gateway.ChatRequest{
			Model:     model,
			MaxTokens: 1200,
			TenantID:  toolTenantID(ctx),
			Messages: []any{map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": prompt},
					map[string]any{"type": "image_url", "image_url": map[string]any{
						"url":    imageURL,
						"detail": detail,
					}},
				},
			}},
		})
		if response.ErrorCode != "" {
			return "", fmt.Errorf("%s: %s", response.ErrorCode, response.Message)
		}
		if strings.TrimSpace(response.Content) == "" {
			return "", errors.New("vision model returned empty content")
		}
		return response.Content, nil
	}
}

// mediaHTTPConfig 是 OpenAI 兼容的音视频/图像端点配置。
//
// 优先读 CHIRON_MEDIA_*，其次复用 OPENAI_*/LLM_*，这样已有密钥的用户
// 不用再配一遍。缺少密钥时各方法返回结构化错误，不发起请求。
type mediaHTTPConfig struct {
	root            string
	baseURL         string
	apiKey          string
	transcribeModel string
	speechModel     string
	imageModel      string
	client          *http.Client
}

// newMediaHTTPConfig 从环境变量构造配置。
func newMediaHTTPConfig(root string) mediaHTTPConfig {
	baseURL := mediaEnv("CHIRON_MEDIA_BASE_URL", "OPENAI_BASE_URL")
	if baseURL == "" {
		baseURL = endpoints.OpenAIAPI
	}
	return mediaHTTPConfig{
		root:            root,
		baseURL:         strings.TrimRight(baseURL, "/"),
		apiKey:          mediaEnv("CHIRON_MEDIA_API_KEY", "OPENAI_API_KEY", "LLM_API_KEY"),
		transcribeModel: mediaEnvDefault("CHIRON_TRANSCRIBE_MODEL", "gpt-4o-mini-transcribe"),
		speechModel:     mediaEnvDefault("CHIRON_TTS_MODEL", "tts-1"),
		imageModel:      mediaEnvDefault("CHIRON_IMAGE_MODEL", "gpt-image-1"),
		client:          &http.Client{Timeout: 120 * time.Second},
	}
}

// mediaEnv 返回第一个非空的环境变量。
func mediaEnv(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

func mediaEnvDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// Transcribe 调用 /audio/transcriptions。
func (c mediaHTTPConfig) Transcribe(ctx context.Context, audioURL, language, prompt string) (string, error) {
	if c.apiKey == "" {
		return "", errors.New("speech_to_text unavailable: set CHIRON_MEDIA_API_KEY or OPENAI_API_KEY")
	}
	audio, filename, err := c.readAudio(ctx, audioURL)
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(audio); err != nil {
		return "", err
	}
	_ = writer.WriteField("model", c.transcribeModel)
	if language != "" {
		_ = writer.WriteField("language", language)
	}
	if prompt != "" {
		_ = writer.WriteField("prompt", prompt)
	}
	if err := writer.Close(); err != nil {
		return "", err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+c.apiKey)
	response, err := c.client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	payload, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("transcription failed: HTTP %d: %s", response.StatusCode, clipMediaText(string(payload), 300))
	}
	var parsed struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return "", fmt.Errorf("transcription response is not JSON: %w", err)
	}
	if strings.TrimSpace(parsed.Text) == "" {
		return "", errors.New("transcription returned empty text")
	}
	return parsed.Text, nil
}

// readAudio 读取本地音频或下载远程音频。
func (c mediaHTTPConfig) readAudio(ctx context.Context, source string) ([]byte, string, error) {
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return nil, "", err
		}
		response, err := c.client.Do(request)
		if err != nil {
			return nil, "", err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return nil, "", fmt.Errorf("download audio failed: HTTP %d", response.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 25<<20))
		if err != nil {
			return nil, "", err
		}
		name := filepath.Base(response.Request.URL.Path)
		if name == "" || name == "." || name == "/" {
			name = "audio.dat"
		}
		return data, name, nil
	}
	target := source
	if !filepath.IsAbs(target) {
		target = filepath.Join(c.root, source)
	}
	rel, err := filepath.Rel(c.root, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return nil, "", fmt.Errorf("audio path escapes workspace: %s", source)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, "", err
	}
	return data, filepath.Base(target), nil
}

// Speech 调用 /audio/speech，返回 base64 供执行器落盘。
func (c mediaHTTPConfig) Speech(ctx context.Context, text, voice, format string, speed float64) (map[string]any, error) {
	if c.apiKey == "" {
		return nil, errors.New("text_to_speech unavailable: set CHIRON_MEDIA_API_KEY or OPENAI_API_KEY")
	}
	if format == "" {
		format = "mp3"
	}
	if voice == "" {
		voice = "alloy"
	}
	if speed <= 0 {
		speed = 1.0
	}
	payload, err := json.Marshal(map[string]any{
		"model":           c.speechModel,
		"input":           text,
		"voice":           voice,
		"response_format": format,
		"speed":           speed,
	})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/audio/speech", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.apiKey)
	response, err := c.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(response.Body, 25<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("speech synthesis failed: HTTP %d: %s", response.StatusCode, clipMediaText(string(data), 300))
	}
	mime := "audio/mpeg"
	switch strings.ToLower(format) {
	case "wav", "pcm":
		mime = "audio/wav"
	case "opus":
		mime = "audio/opus"
	case "aac":
		mime = "audio/aac"
	case "flac":
		mime = "audio/flac"
	}
	return map[string]any{
		"data_base64": base64.StdEncoding.EncodeToString(data),
		"mime":        mime,
		"format":      format,
		"bytes":       len(data),
	}, nil
}

// ImageGen 调用 /images/generations，返回 base64 供执行器落盘。
func (c mediaHTTPConfig) ImageGen(ctx context.Context, prompt, category string, width, height int) (map[string]any, error) {
	if c.apiKey == "" {
		return nil, errors.New("image_generate unavailable: set CHIRON_MEDIA_API_KEY or OPENAI_API_KEY")
	}
	payload, err := json.Marshal(map[string]any{
		"model":           c.imageModel,
		"prompt":          prompt,
		"n":               1,
		"size":            fmt.Sprintf("%dx%d", width, height),
		"response_format": "b64_json",
	})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/images/generations", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.apiKey)
	response, err := c.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(response.Body, 40<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("image generation failed: HTTP %d: %s", response.StatusCode, clipMediaText(string(data), 300))
	}
	var parsed struct {
		Data []struct {
			B64JSON       string `json:"b64_json"`
			URL           string `json:"url"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("image response is not JSON: %w", err)
	}
	if len(parsed.Data) == 0 {
		return nil, errors.New("image generation returned no data")
	}
	result := map[string]any{"prompt": prompt, "category": category}
	if parsed.Data[0].B64JSON != "" {
		result["data_base64"] = parsed.Data[0].B64JSON
	} else if parsed.Data[0].URL != "" {
		downloaded, err := c.downloadBase64(ctx, parsed.Data[0].URL)
		if err != nil {
			return nil, err
		}
		result["data_base64"] = downloaded
	} else {
		return nil, errors.New("image generation returned neither b64_json nor url")
	}
	if parsed.Data[0].RevisedPrompt != "" {
		result["revised_prompt"] = parsed.Data[0].RevisedPrompt
	}
	return result, nil
}

// downloadBase64 把图片 URL 转成 base64（部分兼容端点只回 url）。
func (c mediaHTTPConfig) downloadBase64(ctx context.Context, url string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	response, err := c.client.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("download generated image failed: HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 40<<20))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// videoAnalyzeBackend 用 ffmpeg 抽帧，再逐帧问视觉模型。
func videoAnalyzeBackend(vision func(context.Context, string, string, string) (string, error)) func(context.Context, string, string) (map[string]any, error) {
	return func(ctx context.Context, source, prompt string) (map[string]any, error) {
		if vision == nil {
			return nil, errors.New("video_analyze requires a vision backend")
		}
		ffmpeg, err := exec.LookPath("ffmpeg")
		if err != nil {
			return nil, errors.New("video_analyze requires ffmpeg in PATH")
		}
		dir, err := os.MkdirTemp("", "chiron-video-")
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(dir) }()

		// 每 2 秒一帧，最多 4 帧：足够覆盖短视频的关键画面，又不至于烧掉预算。
		args := []string{
			"-y", "-i", source,
			"-vf", "fps=1/2,scale=1280:-1",
			"-frames:v", "4",
			filepath.Join(dir, "frame-%02d.jpg"),
		}
		output, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("ffmpeg failed: %s", clipMediaText(strings.TrimSpace(string(output)), 400))
		}

		frames := make([]map[string]any, 0, 4)
		for index := 1; index <= 4; index++ {
			data, readErr := os.ReadFile(filepath.Join(dir, fmt.Sprintf("frame-%02d.jpg", index)))
			if readErr != nil {
				break
			}
			dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(data)
			description, visionErr := vision(ctx, dataURL, prompt, "auto")
			if visionErr != nil {
				return nil, visionErr
			}
			frames = append(frames, map[string]any{
				"index":             index,
				"timestamp_seconds": (index - 1) * 2,
				"description":       description,
			})
		}
		if len(frames) == 0 {
			return nil, errors.New("no frames could be extracted from video")
		}
		return map[string]any{
			"frames":      frames,
			"frame_count": len(frames),
			"prompt":      prompt,
			"note":        "按 2 秒间隔抽帧；时间戳为近似值。",
		}, nil
	}
}

// clipMediaText 截断后端错误体，避免把整页 HTML 塞进工具结果。
func clipMediaText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
