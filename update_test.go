package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func release(t *testing.T, source string, contents map[string]string, once ...string) *Manifest {
	manifest := &Manifest{Schema: Schema, Version: "test"}
	for path, content := range contents {
		file := filepath.Join(source, hash([]byte(content)))
		write(t, file, content)
		policy := "managed"
		if slices.Contains(once, path) {
			policy = "once"
		}
		manifest.Files = append(manifest.Files, File{path, "file://" + file, hash([]byte(content)), policy})
	}
	return manifest
}

func TestUpdateKeepsUserDataAndRemovesOldMods(t *testing.T) {
	game, source := t.TempDir(), t.TempDir()
	silent := func(int, int) {}
	first := release(t, source, map[string]string{"mods/a-1.jar": "a1", "options.txt": "fov:1\n"}, "options.txt")
	if err := Apply(t.Context(), game, first, silent); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(game, "options.txt"), "fov:99\nresourcePacks:[\"mine\"]\n")
	write(t, filepath.Join(game, "mods/user.jar"), "user")
	write(t, filepath.Join(game, "saves/world/level.dat"), "world")
	write(t, filepath.Join(game, "mods/legacy.jar"), "old")

	second := release(t, source, map[string]string{"mods/a-2.jar": "a2", "options.txt": "fov:2\n"}, "options.txt")
	second.Retired = []string{"mods/legacy.jar"}
	second.ResourcePacks = []string{"file/pack.zip"}
	if err := Apply(t.Context(), game, second, silent); err != nil {
		t.Fatal(err)
	}

	checks := map[string]string{
		"mods/a-2.jar":          "a2",
		"mods/a-1.jar":          "",
		"mods/legacy.jar":       "",
		"mods/user.jar":         "user",
		"saves/world/level.dat": "world",
		"options.txt":           "fov:99\nresourcePacks:[\"mine\",\"file/pack.zip\"]\n",
	}
	for path, want := range checks {
		if got := read(filepath.Join(game, path)); got != want {
			t.Errorf("%s: ожидалось %q, получено %q", path, want, got)
		}
	}
}

func TestUntouchedSettingsAreUpdated(t *testing.T) {
	game, source := t.TempDir(), t.TempDir()
	silent := func(int, int) {}
	for _, content := range []string{"v1", "v2"} {
		manifest := release(t, source, map[string]string{"config/a.json": content}, "config/a.json")
		if err := Apply(t.Context(), game, manifest, silent); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(filepath.Join(game, "config/a.json")); got != "v2" {
		t.Errorf("настройка не обновилась: %q", got)
	}
}

// Прогон настоящего релиза из dist в пустую папку: FROSTLIGHT_PACK=dist go test -run Release -v
func TestRealRelease(t *testing.T) {
	dist := os.Getenv("FROSTLIGHT_PACK")
	if dist == "" {
		t.Skip("FROSTLIGHT_PACK не задан")
	}
	folder, _ := filepath.Abs(dist)
	manifest, err := LoadManifest(t.Context(), "file://"+filepath.Join(folder, "pack.json"))
	if err != nil {
		t.Fatal(err)
	}
	manifest.Extras = "file://" + filepath.Join(folder, "extras.zip")
	game := t.TempDir()
	for range 2 {
		if err := Apply(t.Context(), game, manifest, func(int, int) {}); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range manifest.Files {
		if file.Policy == "managed" && fileHash(filepath.Join(game, file.Path)) != file.SHA1 {
			t.Errorf("не совпал %s", file.Path)
		}
	}
	t.Logf("установлено файлов: %d", len(manifest.Files))
}

func TestBrokenDownloadChangesNothing(t *testing.T) {
	game, source := t.TempDir(), t.TempDir()
	write(t, filepath.Join(game, "mods/a.jar"), "old")
	manifest := release(t, source, map[string]string{"mods/a.jar": "new"})
	manifest.Files[0].SHA1 = hash([]byte("другое"))

	if err := Apply(t.Context(), game, manifest, func(int, int) {}); err == nil {
		t.Fatal("ожидалась ошибка проверки хеша")
	}
	if got := read(filepath.Join(game, "mods/a.jar")); got != "old" {
		t.Errorf("файл изменён: %q", got)
	}
}

func TestCancelChangesNothing(t *testing.T) {
	game, source := t.TempDir(), t.TempDir()
	manifest := release(t, source, map[string]string{"mods/a.jar": "new"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := Apply(ctx, game, manifest, func(int, int) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("ожидалась отмена, получено %v", err)
	}
	if entries, _ := os.ReadDir(game); len(entries) != 0 {
		t.Errorf("после отмены остались файлы: %v", entries)
	}
}

func TestFailedWriteIsRolledBack(t *testing.T) {
	game := t.TempDir()
	write(t, filepath.Join(game, "mods/a.jar"), "old")
	write(t, filepath.Join(game, "config"), "это файл, а не папка")
	changes := []change{
		{target: filepath.Join(game, "mods/a.jar"), data: []byte("new")},
		{target: filepath.Join(game, "config/b.json"), data: []byte("b")},
	}

	if err := replace(game, changes, nil); err == nil {
		t.Fatal("ожидалась ошибка записи")
	}
	if got := read(filepath.Join(game, "mods/a.jar")); got != "old" {
		t.Errorf("старый файл не вернулся: %q", got)
	}
}

func TestPathsOutsideGameAreRejected(t *testing.T) {
	for _, path := range []string{"../x", "/etc/passwd", "mods/../../x", "saves/a", "mods/../saves/a"} {
		if _, err := safePath("/game", path); err == nil {
			t.Errorf("%s должен быть отклонён", path)
		}
	}
}
