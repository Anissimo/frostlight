package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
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

// dataHome подменяет папку данных лаунчеров на временную
func dataHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	return appData()
}

func TestFreesmUsesItsOwnFolder(t *testing.T) {
	data := dataHome(t)
	manifest := &Manifest{Minecraft: "1.21.1", NeoForge: "1"}
	if _, err := Locate(Freesm, manifest, ""); err == nil || !strings.Contains(err.Error(), Freesm) {
		t.Fatalf("ожидалась ошибка про Freesm, получено %v", err)
	}
	custom := t.TempDir()
	write(t, filepath.Join(data, "FreesmLauncher", "freesmlauncher.cfg"), "[General]\nInstanceDir="+custom+"\n")
	target, err := Locate(Freesm, manifest, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(custom, Name, ".minecraft"); target.Game != want {
		t.Errorf("ожидалось %s, получено %s", want, target.Game)
	}
}

// Поставили в Prism, папку перенесли в Freesm: старый выбор сбрасывается, обновляется перенесённая папка
func TestInstanceMovedFromPrismToFreesmIsUpdated(t *testing.T) {
	data := dataHome(t)
	defer func() { settings = Settings{} }()
	source := t.TempDir()
	first := release(t, source, map[string]string{"mods/a-1.jar": "a1"})
	first.Version = "2.8"
	old := filepath.Join(data, "PrismLauncher", "instances", Name)
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	target, err := Locate(Prism, first, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := deploy(t.Context(), target, first, func(string, int) {}); err != nil {
		t.Fatal(err)
	}
	if err := saveSettings(Settings{Launcher: Prism, Game: target.Game}); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(target.Game, "saves/world/level.dat"), "world")

	moved := filepath.Join(data, "FreesmLauncher", "instances", "Frostlight друга")
	if err := os.MkdirAll(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	loadSettings()
	if settings.Launcher != "" {
		t.Errorf("программа помнит пропавшую папку: %+v", settings)
	}

	second := release(t, source, map[string]string{"mods/a-2.jar": "a2"})
	second.Version = "2.9"
	if target, err = Locate(Freesm, second, ""); err != nil {
		t.Fatal(err)
	}
	if target.Game != filepath.Join(moved, ".minecraft") {
		t.Fatalf("найдена не та папка: %s", target.Game)
	}
	if err := deploy(t.Context(), target, second, func(string, int) {}); err != nil {
		t.Fatal(err)
	}
	if ReadState(target.Game).Version != "2.9" || exists(filepath.Join(target.Game, "mods/a-1.jar")) ||
		read(filepath.Join(target.Game, "mods/a-2.jar")) != "a2" || read(filepath.Join(target.Game, "saves/world/level.dat")) != "world" {
		t.Error("перенесённая сборка обновилась неправильно")
	}
}

func TestGameFolderFollowsPrismRule(t *testing.T) {
	instance := t.TempDir()
	if got := gameFolder(instance); filepath.Base(got) != ".minecraft" {
		t.Errorf("новый инстанс: %s", got)
	}
	if err := os.MkdirAll(filepath.Join(instance, "minecraft"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := gameFolder(instance); filepath.Base(got) != "minecraft" {
		t.Errorf("есть папка minecraft: %s", got)
	}
}

func TestPropertyIsUnescaped(t *testing.T) {
	cases := map[string]string{
		`C\:\\Users\\john\\AppData\\Roaming\\.minecraft`:  `C:\Users\john\AppData\Roaming\.minecraft`,
		`D\:\\\u0418\u0433\u0440\u044B\\minecraft`:        `D:\Игры\minecraft`,
		`/Users/me/Library/Application Support/minecraft`: `/Users/me/Library/Application Support/minecraft`,
	}
	for value, want := range cases {
		if got := unescapeProperty(value); got != want {
			t.Errorf("%s: ожидалось %q, получено %q", value, want, got)
		}
	}
}

func TestTLauncherFolderIsReadFromLatestSettings(t *testing.T) {
	data := dataHome(t)
	folder := filepath.Join(data, ".tlauncher")
	if runtime.GOOS == "darwin" {
		folder = filepath.Join(data, "tlauncher")
	}
	if got := tlauncherRoot(); got != "" {
		t.Errorf("без лаунчера найдено %q", got)
	}
	older, newer := t.TempDir(), filepath.Join(t.TempDir(), "Minecraft")
	for _, path := range []string{filepath.Join(older, "versions"), filepath.Join(newer, "game", "versions")} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	escape := strings.NewReplacer(`\`, `\\`, ":", `\:`).Replace
	first, second := filepath.Join(folder, "tlauncher-2.0.properties"), filepath.Join(folder, "legacy.properties")
	write(t, first, "minecraft.gamedir="+escape(older)+"\r\n")
	write(t, second, "minecraft.gamedir="+escape(newer)+"\r\n")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(first, past, past); err != nil {
		t.Fatal(err)
	}
	if got := tlauncherRoot(); got != filepath.Join(newer, "game") {
		t.Errorf("найдено %q", got)
	}
}
