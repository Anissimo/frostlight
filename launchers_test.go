package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCurseForgeRootFromSettings(t *testing.T) {
	storage := []byte(`{"minecraft-settings":"{\"minecraftRoot\":\"D:\\\\Games\\\\cf\\\\minecraft\"}"}`)
	if got := curseForgeRoot(storage); got != `D:\Games\cf\minecraft` {
		t.Errorf("получено %q", got)
	}
}

func TestSeparateVersionAndProfile(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "versions/neoforge-1/neoforge-1.json"), `{"id":"neoforge-1","inheritsFrom":"1.21.1"}`)
	write(t, filepath.Join(root, "launcher_profiles.json"), `{"profiles":{"mine":{"name":"моё"}}}`)

	game, err := prepareVersion(root, &Manifest{NeoForge: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := addProfile(filepath.Join(root, "launcher_profiles.json"), game); err != nil {
		t.Fatal(err)
	}

	if game != filepath.Join(root, "versions", Name) {
		t.Errorf("папка игры %s", game)
	}
	for file, want := range map[string]string{
		filepath.Join(game, Name+".json"):             `"id": "Frostlight SMP"`,
		filepath.Join(root, "launcher_profiles.json"): `"mine"`,
	} {
		if data, _ := os.ReadFile(file); !contains(data, want) {
			t.Errorf("%s: нет %s", file, want)
		}
	}
}

func contains(data []byte, part string) bool { return bytes.Contains(data, []byte(part)) }

// Настоящая установка в пустую папку Minecraft: FROSTLIGHT_E2E=папка go test -run EndToEnd -v
func TestEndToEndVersion(t *testing.T) {
	root := os.Getenv("FROSTLIGHT_E2E")
	if root == "" {
		t.Skip("FROSTLIGHT_E2E не задан")
	}
	if err := os.MkdirAll(filepath.Join(root, "versions"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest, err := LoadManifest("https://github.com/Anissimo/frostlight/releases/latest/download/pack.json")
	if err != nil {
		t.Fatal(err)
	}
	game, err := GameDir(Custom, manifest, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(game, manifest, func(int, int) {}); err != nil {
		t.Fatal(err)
	}
	mods, _ := filepath.Glob(filepath.Join(game, "mods", "*.jar"))
	t.Logf("папка %s, модов %d", game, len(mods))
}
