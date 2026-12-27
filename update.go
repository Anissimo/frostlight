package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Schema растёт только при несовместимом изменении формата манифеста.
// Старый установщик не трогает сборку с более новым форматом, а просит обновиться.
const Schema = 1

type File struct {
	Path string `json:"path"`
	// URL пустой, если файл лежит в extras.zip релиза
	URL    string `json:"url,omitempty"`
	SHA1   string `json:"sha1"`
	Policy string `json:"policy"` // managed: всегда как в сборке, once: только если файла нет
}

type Manifest struct {
	Schema        int      `json:"schema"`
	Version       string   `json:"version"`
	Minecraft     string   `json:"minecraft"`
	NeoForge      string   `json:"neoforge"`
	Server        string   `json:"server"`
	Extras        string   `json:"extras"`
	CurseForgeZip string   `json:"curseforgeZip"`
	Files         []File   `json:"files"`
	Retired       []string `json:"retired"` // файлы старых версий, которые надо убрать
	Installer     string   `json:"installer"`
	InstallerPage string   `json:"installerPage"`
	ResourcePacks []string `json:"resourcePacks"`
}

type State struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"`
	// Defaults: настройки, которые мы поставили; пока игрок их не менял, их можно обновлять
	Defaults map[string]string `json:"defaults"`
}

const (
	stateName  = ".frostlight.json"
	backupName = ".frostlight-backup"
)

var client = &http.Client{Timeout: 15 * time.Minute}

func fetch(ctx context.Context, url string) ([]byte, error) {
	if path, local := strings.CutPrefix(url, "file://"); local {
		return os.ReadFile(path)
	}
	if !strings.HasPrefix(url, "https://") {
		return nil, fmt.Errorf("небезопасный адрес: %s", url)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "frostlight-installer")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, response.Status)
	}
	return io.ReadAll(io.LimitReader(response.Body, 1<<29))
}

func LoadManifest(ctx context.Context, url string) (*Manifest, error) {
	data, err := fetch(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("нет связи с GitHub, проверь интернет: %w", err)
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("манифест не читается: %w", err)
	}
	if manifest.Schema > Schema {
		return nil, errors.New("сборка новее установщика, скачай новый установщик")
	}
	return &manifest, nil
}

// safePath не даёт манифесту писать за пределы папки игры
func safePath(game, relative string) (string, error) {
	clean := filepath.FromSlash(relative)
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("недопустимый путь: %s", relative)
	}
	top := strings.Split(filepath.ToSlash(filepath.Clean(clean)), "/")[0]
	if !slices.Contains([]string{"mods", "resourcepacks", "config", "options.txt", "servers.dat"}, top) {
		return "", fmt.Errorf("недопустимый путь: %s", relative)
	}
	return filepath.Join(game, clean), nil
}

func hash(data []byte) string {
	sum := sha1.Sum(data)
	return hex.EncodeToString(sum[:])
}

func fileHash(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return hash(data)
}

func ReadState(game string) State {
	state := State{Files: map[string]string{}}
	data, err := os.ReadFile(filepath.Join(game, stateName))
	if err == nil {
		_ = json.Unmarshal(data, &state)
	}
	if state.Files == nil {
		state.Files = map[string]string{}
	}
	return state
}

func unzip(data []byte) (map[string][]byte, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		stream, err := entry.Open()
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(io.LimitReader(stream, 1<<29))
		stream.Close()
		if err != nil {
			return nil, err
		}
		files[entry.Name] = content
	}
	return files, nil
}

type change struct {
	file   File
	target string
	data   []byte
}

// download качает файлы в несколько потоков и сверяет каждый с манифестом
func download(ctx context.Context, manifest *Manifest, changes []change, progress func(done, total int)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	extras := sync.OnceValues(func() (map[string][]byte, error) {
		archive, err := fetch(ctx, manifest.Extras)
		if err != nil {
			return nil, err
		}
		return unzip(archive)
	})
	var group sync.WaitGroup
	var lock sync.Mutex
	done := 0
	slots := make(chan struct{}, 6)
	for index := range changes {
		group.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			item := &changes[index]
			var err error
			if item.file.URL != "" {
				item.data, err = fetch(ctx, item.file.URL)
			} else {
				var files map[string][]byte
				files, err = extras()
				item.data = files[item.file.Path]
			}
			if err == nil && hash(item.data) != item.file.SHA1 {
				err = errors.New("файл повреждён или подменён")
			}
			if err != nil {
				cancel(fmt.Errorf("%s: %w", item.file.Path, err))
				return
			}
			lock.Lock()
			done++
			progress(done, len(changes))
			lock.Unlock()
		})
	}
	group.Wait()
	return context.Cause(ctx)
}

// Apply сначала скачивает и проверяет всё, и только потом меняет папку игры.
// Отмена во время скачивания ничего не меняет, сбой при записи откатывается.
// Заменённые и убранные файлы переезжают в .frostlight-backup.
func Apply(ctx context.Context, game string, manifest *Manifest, progress func(done, total int)) error {
	state := ReadState(game)
	var changes []change
	next := State{Version: manifest.Version, Files: map[string]string{}, Defaults: map[string]string{}}

	for _, file := range manifest.Files {
		target, err := safePath(game, file.Path)
		if err != nil {
			return err
		}
		current := fileHash(target)
		if file.Policy == "once" {
			previous := state.Defaults[file.Path]
			if current != "" && current != file.SHA1 && current != previous {
				next.Defaults[file.Path] = previous // игрок изменил, не трогаем
				continue
			}
			next.Defaults[file.Path] = file.SHA1
		} else {
			next.Files[file.Path] = file.SHA1
		}
		if current != file.SHA1 {
			changes = append(changes, change{file: file, target: target})
		}
	}
	obsolete := slices.Clone(manifest.Retired)
	for path := range state.Files {
		if !slices.ContainsFunc(manifest.Files, func(f File) bool { return f.Path == path }) {
			obsolete = append(obsolete, path)
		}
	}
	var remove []string
	for _, path := range obsolete {
		target, err := safePath(game, path)
		if err != nil {
			return err
		}
		remove = append(remove, target)
	}
	if err := download(ctx, manifest, changes, progress); err != nil {
		return err
	}
	if err := replace(game, changes, remove); err != nil {
		return err
	}
	if err := enablePacks(game, manifest.ResourcePacks); err != nil {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(game, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(game, stateName), data, 0o644)
}

// replace меняет файлы целиком или никак: при ошибке возвращает всё на место
func replace(game string, changes []change, remove []string) (err error) {
	backup := filepath.Join(game, backupName, time.Now().Format("20060102-150405"))
	var undo []func()
	defer func() {
		if err != nil {
			for _, step := range slices.Backward(undo) {
				step()
			}
			err = fmt.Errorf("файлы сборки заняты, закрой игру и повтори: %w", err)
		}
	}()
	move := func(target string) error {
		if !exists(target) {
			return nil
		}
		relative, err := filepath.Rel(game, target)
		if err != nil {
			return err
		}
		saved := filepath.Join(backup, relative)
		if err := os.MkdirAll(filepath.Dir(saved), 0o755); err != nil {
			return err
		}
		if err := os.Rename(target, saved); err != nil {
			return err
		}
		undo = append(undo, func() { _ = os.Rename(saved, target) })
		return nil
	}
	for _, target := range remove {
		if err := move(target); err != nil {
			return err
		}
	}
	for _, item := range changes {
		if err := move(item.target); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(item.target), 0o755); err != nil {
			return err
		}
		undo = append(undo, func() { _ = os.Remove(item.target) })
		if err := os.WriteFile(item.target, item.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

var packLine = regexp.MustCompile(`(?m)^resourcePacks:([^\r\n]*)`)

// MergePacks ставит паки сборки в нужном порядке и сохраняет личные паки игрока
func MergePacks(current, wanted []string) []string {
	var result []string
	for _, pack := range current {
		if !slices.Contains(wanted, pack) {
			result = append(result, pack)
		}
	}
	return append(result, wanted...)
}

func enablePacks(game string, wanted []string) error {
	path := filepath.Join(game, "options.txt")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || len(wanted) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	match := packLine.FindSubmatch(data)
	var current []string
	if match != nil {
		if err := json.Unmarshal(match[1], &current); err != nil {
			return nil
		}
	}
	encoded, err := json.Marshal(MergePacks(current, wanted))
	if err != nil {
		return err
	}
	line := append([]byte("resourcePacks:"), encoded...)
	if match == nil {
		data = append(append(data, '\n'), line...)
	} else {
		data = packLine.ReplaceAllLiteral(data, line)
	}
	return os.WriteFile(path, data, 0o644)
}
