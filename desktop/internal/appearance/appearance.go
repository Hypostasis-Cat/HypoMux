package appearance

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"

	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxBackgroundBytes       = 20 << 20
	maxAppearancePayload     = 28 << 20
	AppearanceBackgroundPath = "/hypomux/appearance/background"
)

type appearanceDocument struct {
	Version          int            `json:"version"`
	Settings         map[string]any `json:"settings"`
	BackgroundFile   string         `json:"background_file,omitempty"`
	BackgroundSHA256 string         `json:"background_sha256,omitempty"`
}

type AppearanceService struct {
	mu        sync.Mutex
	path      string
	writeFile func(string, []byte, os.FileMode) error
}

func (s *AppearanceService) write(path string, content []byte) error {
	if s.writeFile != nil {
		return s.writeFile(path, content, 0o600)
	}
	return storage.WriteFile(path, content, 0o600)
}

func NewAppearanceService() *AppearanceService {
	return &AppearanceService{path: filepath.Join(storage.Directory(), "appearance.json")}
}

// StartupMode reads only the saved palette hint before WebView2 starts.
// Leave wallpaper validation and error reporting to Load.
//
//wails:ignore
func (s *AppearanceService) StartupMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	document, err := s.readDocumentLocked()
	if err != nil {
		return ""
	}
	mode, _ := document.Settings["mode"].(string)
	switch mode {
	case "light", "dark", "system":
		return mode
	}
	return ""
}

func (s *AppearanceService) Load() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *AppearanceService) Save(payload string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(payload) == 0 || len(payload) > maxAppearancePayload {
		return "", fmt.Errorf("外观设置为空或超过 %d MiB", maxAppearancePayload>>20)
	}
	var settings map[string]any
	if err := json.Unmarshal([]byte(payload), &settings); err != nil {
		return "", fmt.Errorf("外观设置格式无效：%w", err)
	}
	if len(settings) == 0 {
		return "", fmt.Errorf("外观设置必须是非空 JSON 对象")
	}
	current, err := s.readDocumentLocked()
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("读取现有外观设置失败，已保留原文件：%w", err)
	}
	document := appearanceDocument{Version: 1, Settings: settings}
	committed := false
	newBackground := ""
	defer func() {
		if !committed && newBackground != "" {
			_ = os.Remove(newBackground)
		}
	}()
	backgroundSource, _ := settings["backgroundSource"].(string)
	backgroundURL, _ := settings["localBackgroundUrl"].(string)
	delete(settings, "localBackgroundUrl")
	delete(settings, "localBackgroundMime")
	delete(settings, "localBackgroundUnavailable")

	if backgroundSource == "local" {
		if strings.HasPrefix(backgroundURL, "data:") {
			content, extension, mimeType, err := decodeBackgroundDataURL(backgroundURL)
			if err != nil {
				return "", err
			}
			digest := sha256.Sum256(content)
			document.BackgroundSHA256 = hex.EncodeToString(digest[:])
			// Never replace a resource referenced by the current JSON before the
			// new document commits. A crash can leave an orphan, not a broken old image.
			document.BackgroundFile = "background-" + document.BackgroundSHA256 + extension
			backgroundPath := filepath.Join(storage.Directory(), "appearance", document.BackgroundFile)
			_, statErr := os.Stat(backgroundPath)
			// An explicit upload can repair a damaged file, even if its size
			// did not change. Slider edits never supply the image bytes.
			if err := s.write(backgroundPath, content); err != nil {
				return "", fmt.Errorf("保存背景图片失败，请检查配置目录权限：%w", err)
			}
			if os.IsNotExist(statErr) {
				newBackground = backgroundPath
			}
			settings["localBackgroundMime"] = mimeType
		} else if current.BackgroundFile != "" {
			if backgroundURL != "" && backgroundURL != AppearanceBackgroundPath+"?v="+current.BackgroundSHA256 {
				return "", fmt.Errorf("本地背景已变更，请重新选择图片")
			}
			document.BackgroundFile = current.BackgroundFile
			document.BackgroundSHA256 = current.BackgroundSHA256
		} else {
			return "", fmt.Errorf("本地背景设置缺少图片数据")
		}
	}
	// Check the referenced asset before committing. A metadata-only edit must
	// not silently turn a vanished photo into a successful system background.
	response, err := appearancePayload(document, false)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return "", fmt.Errorf("序列化外观设置失败：%w", err)
	}
	if err := s.write(s.path, data); err != nil {
		return "", fmt.Errorf("保存外观设置失败：%w", err)
	}
	committed = true
	if current.BackgroundFile != "" && current.BackgroundFile != document.BackgroundFile {
		_ = os.Remove(filepath.Join(storage.Directory(), "appearance", filepath.Base(current.BackgroundFile)))
	}
	return response, nil
}

func (s *AppearanceService) loadLocked() (string, error) {
	document, err := s.readDocumentLocked()
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return appearancePayload(document, true)
}

// Verify the stored digest on load. Metadata-only edits need just the header.
// A missing or corrupt photo is recoverable. An I/O failure must still block
// writes so a temporary access problem cannot destroy the user's settings.
func storedBackgroundType(document appearanceDocument, verify bool) (string, error) {
	if document.BackgroundFile == "" {
		return "", nil
	}
	path := filepath.Join(storage.Directory(), "appearance", filepath.Base(document.BackgroundFile))
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	var header [30]byte
	n, err := io.ReadFull(file, header[:])
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", err
	}
	mimeType, _, valid := detectBackgroundType(header[:n])
	if !valid {
		return "", nil
	}
	if verify && len(document.BackgroundSHA256) == sha256.Size*2 {
		digest := sha256.New()
		digest.Write(header[:n])
		copied, err := io.Copy(digest, io.LimitReader(file, int64(maxBackgroundBytes-n+1)))
		if err != nil {
			return "", err
		}
		if copied+int64(n) > maxBackgroundBytes || hex.EncodeToString(digest.Sum(nil)) != document.BackgroundSHA256 {
			return "", nil
		}
	}
	return mimeType, nil
}

func appearancePayload(document appearanceDocument, allowMissing bool) (string, error) {
	settings := cloneAnyMap(document.Settings)
	delete(settings, "localBackgroundUnavailable")
	if settings["backgroundSource"] == "local" {
		mimeType, err := storedBackgroundType(document, allowMissing)
		if err != nil {
			return "", fmt.Errorf("读取背景图片失败：%w", err)
		}
		if mimeType == "" {
			if !allowMissing {
				return "", fmt.Errorf("本地背景图片已丢失或损坏，请重新选择图片")
			}
			settings["backgroundSource"] = "system"
			settings["localBackgroundUnavailable"] = true
			delete(settings, "localBackgroundUrl")
			delete(settings, "localBackgroundMime")
		} else {
			settings["localBackgroundMime"] = mimeType
			settings["localBackgroundUrl"] = AppearanceBackgroundPath + "?v=" + document.BackgroundSHA256
		}
	}
	payload, err := json.Marshal(settings)
	if err != nil {
		return "", fmt.Errorf("读取外观设置失败：%w", err)
	}
	return string(payload), nil
}

// NewAppearanceBackgroundHandler keeps the persisted image out of Wails
// binding responses without exposing an http.ResponseWriter method as a Wails
// service binding.
func NewAppearanceBackgroundHandler(service *AppearanceService) http.Handler {
	return http.HandlerFunc(service.serveBackground)
}

// Returning a multi-megabyte Data URL from Load or Save can exceed WebView2's
// response buffering and make the frontend treat a valid appearance document
// as a failed load. The WebView fetches the image from this same-origin route
// instead.
func (s *AppearanceService) serveBackground(response http.ResponseWriter, request *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	document, err := s.readDocumentLocked()
	if err != nil || document.BackgroundFile == "" {
		http.NotFound(response, request)
		return
	}
	if version := request.URL.Query().Get("v"); version != "" && version != document.BackgroundSHA256 {
		http.NotFound(response, request)
		return
	}

	path := filepath.Join(storage.Directory(), "appearance", filepath.Base(document.BackgroundFile))
	content, err := os.ReadFile(path)
	if err != nil {
		http.NotFound(response, request)
		return
	}
	mimeType, _, valid := detectBackgroundType(content)
	if !valid {
		http.Error(response, "invalid background image", http.StatusUnsupportedMediaType)
		return
	}
	response.Header().Set("Content-Type", mimeType)
	response.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(response, request, filepath.Base(path), time.Time{}, bytes.NewReader(content))
}

func (s *AppearanceService) readDocumentLocked() (appearanceDocument, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return appearanceDocument{}, err
	}
	var document appearanceDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return appearanceDocument{}, fmt.Errorf("外观设置文件损坏：%w", err)
	}
	if document.Version != 1 || document.Settings == nil {
		return appearanceDocument{}, fmt.Errorf("不支持的外观设置版本")
	}
	return document, nil
}

func decodeBackgroundDataURL(value string) ([]byte, string, string, error) {
	header, encoded, ok := strings.Cut(value, ",")
	headerLower := strings.ToLower(strings.TrimSpace(header))
	if !ok || !strings.HasPrefix(headerLower, "data:") || !strings.HasSuffix(headerLower, ";base64") {
		return nil, "", "", fmt.Errorf("背景图片必须使用 base64 Data URL")
	}
	content, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, "", "", fmt.Errorf("背景图片编码无效：%w", err)
	}
	if len(content) == 0 || len(content) > maxBackgroundBytes {
		return nil, "", "", fmt.Errorf("背景图片为空或超过 %d MiB", maxBackgroundBytes>>20)
	}
	mimeType, extension, valid := detectBackgroundType(content)
	if !valid {
		return nil, "", "", fmt.Errorf("背景图片格式不支持")
	}
	// File.type is derived from the filename/OS association and may be empty or
	// wrong after a user renames an image. Trust validated magic bytes instead
	// of rejecting an otherwise valid background because of its declared MIME.
	if mimeType == "image/png" || mimeType == "image/jpeg" {
		config, _, err := image.DecodeConfig(bytes.NewReader(content))
		if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 16384 || config.Height > 16384 {
			return nil, "", "", fmt.Errorf("背景图片内容损坏或尺寸超过 16384×16384")
		}
	}
	return content, extension, mimeType, nil
}

func detectBackgroundType(content []byte) (string, string, bool) {
	switch {
	case len(content) >= 8 && bytes.Equal(content[:8], []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", ".png", true
	case len(content) >= 3 && content[0] == 0xff && content[1] == 0xd8 && content[2] == 0xff:
		return "image/jpeg", ".jpg", true
	case len(content) >= 26 && content[0] == 'B' && content[1] == 'M':
		return "image/bmp", ".bmp", true
	case len(content) >= 30 && bytes.Equal(content[:4], []byte("RIFF")) && bytes.Equal(content[8:12], []byte("WEBP")):
		return "image/webp", ".webp", true
	default:
		return "", "", false
	}
}

func cloneAnyMap(value map[string]any) map[string]any {
	result := make(map[string]any, len(value))
	for key, item := range value {
		result[key] = item
	}
	return result
}
