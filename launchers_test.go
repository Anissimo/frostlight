package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCurseForgeRootFromSettings(t *testing.T) {
	storage := []byte(`{"minecraft-settings":"{\"minecraftRoot\":\"D:\\\\Games\\\\cf\\\\minecraft\"}"}`)
	if got := curseForgeRoot(storage); got != `D:\Games\cf\minecraft` {
		t.Errorf("получено %q", got)
	}
}

func TestVersionsFolderIsFoundFromAnyChoice(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "launcher", "Minecraft", "game")
	version := filepath.Join(root, "versions", "1.21.1")
	if err := os.MkdirAll(version, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, choice := range []string{filepath.Join(base, "launcher"), filepath.Dir(root), root, filepath.Dir(version), version} {
		if got := FindRoot(choice); got != root {
			t.Errorf("выбрано %s, найдено %q", choice, got)
		}
	}
	if got := FindRoot(t.TempDir()); got != "" {
		t.Errorf("в пустой папке найдено %q", got)
	}
}

func TestVersionIsSelfContained(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "versions/1.21.1/1.21.1.json"), `{"id":"1.21.1","mainClass":"vanilla","assets":"17",
		"libraries":[{"name":"a:a:1"},{"name":"b:b:1"}],"arguments":{"game":["--gameDir","${game_directory}"],"jvm":["-cp"]}}`)
	write(t, filepath.Join(root, "versions/neoforge-1/neoforge-1.json"), `{"id":"neoforge-1","inheritsFrom":"1.21.1","mainClass":"loader",
		"libraries":[{"name":"a:a:1"},{"name":"n:n:1"}],"arguments":{"game":["--fml"],"jvm":["-p"]}}`)
	game := filepath.Join(root, "versions", Name)
	if err := os.MkdirAll(game, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeVersion(root, &Manifest{Minecraft: "1.21.1", NeoForge: "1"}); err != nil {
		t.Fatal(err)
	}
	version, err := readJSON(filepath.Join(game, Name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	arguments := version["arguments"].(map[string]any)["game"].([]any)
	if version["id"] != Name || version["mainClass"] != "loader" || version["assets"] != "17" || version["inheritsFrom"] != nil {
		t.Errorf("неверная версия: %v", version)
	}
	if arguments[1] != game || arguments[2] != "--fml" {
		t.Errorf("неверные аргументы: %v", arguments)
	}
	if count := len(version["libraries"].([]any)); count != 3 {
		t.Errorf("библиотек %d, ожидалось 3", count)
	}
}

func TestProfileKeepsOtherProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launcher_profiles.json")
	write(t, path, `{"profiles":{"mine":{"name":"моё"}}}`)
	if err := addProfile(path, "game"); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"mine"`, `"frostlight"`, `"lastVersionId": "Frostlight SMP"`} {
		if !strings.Contains(read(path), part) {
			t.Errorf("нет %s", part)
		}
	}
}

// Настоящая установка, versions спрятана глубже выбранной папки: FROSTLIGHT_E2E=папка go test -run EndToEnd -v
func TestEndToEndVersion(t *testing.T) {
	chosen := os.Getenv("FROSTLIGHT_E2E")
	if chosen == "" {
		t.Skip("FROSTLIGHT_E2E не задан")
	}
	if err := os.MkdirAll(filepath.Join(chosen, "game", "versions"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, err := LoadManifest(t.Context(), "https://github.com/Anissimo/frostlight/releases/latest/download/pack.json")
	if err != nil {
		t.Fatal(err)
	}
	target, err := Locate(Custom, manifest, chosen)
	if err != nil {
		t.Fatal(err)
	}
	if err := deploy(t.Context(), target, manifest, func(string, int) {}); err != nil {
		t.Fatal(err)
	}
	mods, _ := filepath.Glob(filepath.Join(target.Game, "mods", "*.jar"))
	entries, _ := os.ReadDir(chosen)
	t.Logf("версия %s, модов %d, в выбранной папке: %v", target.Game, len(mods), entries)
	if len(mods) < 80 || len(entries) != 1 || !exists(filepath.Join(target.Game, Name+".json")) {
		t.Error("установка неполная или задела выбранную папку")
	}
}

func TestCancelledDeployLeavesNoVersion(t *testing.T) {
	root := t.TempDir()
	target := &Target{
		Game:    filepath.Join(root, "versions", Name),
		prepare: func(ctx context.Context) error { return context.Canceled },
		finish:  func() error { t.Error("finish не должен вызываться"); return nil },
	}
	if err := deploy(t.Context(), target, &Manifest{}, func(string, int) {}); err == nil {
		t.Fatal("ожидалась отмена")
	}
	if exists(target.Game) {
		t.Error("осталась пустая версия")
	}
}

func TestOldFlatInstallStartsOver(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	defer func() { settings = Settings{} }()
	old := t.TempDir()
	write(t, filepath.Join(old, stateName), `{"version":"2.6"}`)
	if err := saveSettings(Settings{Launcher: Custom, Folder: old, Game: old}); err != nil {
		t.Fatal(err)
	}
	loadSettings()
	if settings.Game != "" || settings.Launcher != "" {
		t.Errorf("старая установка не сброшена: %+v", settings)
	}
}
