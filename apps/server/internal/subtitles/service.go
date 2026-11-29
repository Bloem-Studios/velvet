// Package subtitles owns bounded text attachment conversion and managed delivery.
package subtitles

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Velvet-Project/velvet-server/internal/assetstore"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const MaxBytes = 2 << 20

var languagePattern = regexp.MustCompile(`^[A-Za-z]{2,8}(?:-[A-Za-z0-9]{1,8})*$`)
var timestampPattern = regexp.MustCompile(`^(?:(\d{1,3}):)?([0-5]\d):([0-5]\d)[.,](\d{3})$`)

type Repository interface {
	ListSceneSubtitles(context.Context, string, string) ([]storage.SceneSubtitle, error)
	PutSceneSubtitle(context.Context, storage.SceneSubtitle) (storage.SceneSubtitle, error)
	GetSceneSubtitle(context.Context, string, string, string) (storage.SceneSubtitle, error)
	DeleteSceneSubtitle(context.Context, string, string, string) error
}
type Service struct {
	repository Repository
	assets     *assetstore.Store
}

func New(repository Repository, assets *assetstore.Store) *Service {
	return &Service{repository, assets}
}
func (s *Service) List(ctx context.Context, library, scene string) ([]storage.SceneSubtitle, error) {
	return s.repository.ListSceneSubtitles(ctx, library, scene)
}
func (s *Service) Delete(ctx context.Context, library, scene, id string) error {
	return s.repository.DeleteSceneSubtitle(ctx, library, scene, id)
}
func (s *Service) Open(ctx context.Context, library, scene, id string) (storage.SceneSubtitle, *assetstore.File, error) {
	v, err := s.repository.GetSceneSubtitle(ctx, library, scene, id)
	if err != nil {
		return v, nil, err
	}
	if s.assets == nil {
		return v, nil, assetstore.ErrUnavailable
	}
	file, err := s.assets.Open(ctx, v.ContentRef)
	return v, file, err
}
func (s *Service) Attach(ctx context.Context, library, scene, filename, label, language, content string) (storage.SceneSubtitle, error) {
	if s.assets == nil {
		return storage.SceneSubtitle{}, assetstore.ErrUnavailable
	}
	// Validate the catalog target before publishing any bytes.
	if _, err := s.List(ctx, library, scene); err != nil {
		return storage.SceneSubtitle{}, err
	}
	ext := strings.ToLower(filepath.Ext(filename))
	if ext != ".srt" && ext != ".vtt" {
		return storage.SceneSubtitle{}, storage.ErrSubtitleInvalid
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	}
	if len(label) > 240 || label == "" || strings.ContainsAny(label, "\x00\r\n") {
		return storage.SceneSubtitle{}, storage.ErrSubtitleInvalid
	}
	language = strings.TrimSpace(language)
	if language == "" {
		language = "und"
	}
	if len(language) > 63 || !languagePattern.MatchString(language) {
		return storage.SceneSubtitle{}, storage.ErrSubtitleInvalid
	}
	normalized, err := normalize(content, ext)
	if err != nil {
		return storage.SceneSubtitle{}, err
	}
	staged, err := os.CreateTemp("", "velvet-subtitle-*.vtt")
	if err != nil {
		return storage.SceneSubtitle{}, err
	}
	defer os.Remove(staged.Name())
	if _, err = staged.WriteString(normalized); err != nil {
		staged.Close()
		return storage.SceneSubtitle{}, err
	}
	if err = staged.Close(); err != nil {
		return storage.SceneSubtitle{}, err
	}
	// Content addressing keeps re-attachments idempotent without modifying media.
	key := fmt.Sprintf("subtitle-%x.vtt", sha256.Sum256([]byte(normalized)))
	published, err := s.assets.Publish(ctx, key, staged.Name())
	if err != nil {
		return storage.SceneSubtitle{}, err
	}
	return s.repository.PutSceneSubtitle(ctx, storage.SceneSubtitle{LibraryID: library, SceneID: scene, Label: label, Language: language, ContentRef: published.Key, SHA256: published.SHA256, SizeBytes: published.Size})
}
func parseTimecode(raw string) (int64, bool) {
	m := timestampPattern.FindStringSubmatch(raw)
	if m == nil {
		return 0, false
	}
	n := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }
	return ((n(m[1])*60+n(m[2]))*60+n(m[3]))*1000 + n(m[4]), true
}
func timecode(n int64) string {
	return fmt.Sprintf("%02d:%02d:%02d.%03d", n/3600000, n/60000%60, n/1000%60, n%1000)
}
func normalize(content, ext string) (string, error) {
	invalid := storage.ErrSubtitleInvalid
	if len(content) == 0 || len(content) > MaxBytes || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return "", invalid
	}
	for _, r := range content {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return "", invalid
		}
	}
	content = strings.TrimPrefix(strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n"), "\ufeff")
	lines := strings.Split(content, "\n")
	i := 0
	if ext == ".vtt" {
		if !strings.HasPrefix(lines[0], "WEBVTT") {
			return "", invalid
		}
		i = 1
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			i++
		}
	}
	var out strings.Builder
	out.WriteString("WEBVTT\n\n")
	count := 0
	for i < len(lines) {
		for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
			i++
		}
		if i >= len(lines) {
			break
		}
		if strings.HasPrefix(lines[i], "NOTE") {
			for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
				i++
			}
			continue
		}
		if lines[i] == "STYLE" || lines[i] == "REGION" {
			return "", invalid
		}
		if !strings.Contains(lines[i], " --> ") {
			i++
		}
		if i >= len(lines) {
			return "", invalid
		}
		parts := strings.Fields(lines[i])
		if len(parts) < 3 || parts[1] != "-->" {
			return "", invalid
		}
		start, ok := parseTimecode(parts[0])
		if !ok {
			return "", invalid
		}
		end, ok := parseTimecode(parts[2])
		if !ok || end <= start {
			return "", invalid
		}
		i++
		payload := []string{}
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			payload = append(payload, lines[i])
			i++
		}
		if len(payload) == 0 || len(strings.Join(payload, "\n")) > 8192 {
			return "", invalid
		}
		count++
		if count > 20000 {
			return "", invalid
		}
		out.WriteString(timecode(start) + " --> " + timecode(end) + "\n" + strings.Join(payload, "\n") + "\n\n")
	}
	if count == 0 || out.Len() > MaxBytes {
		return "", invalid
	}
	return out.String(), nil
}
