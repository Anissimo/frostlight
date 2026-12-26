package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const (
	Prism      = "Prism Launcher"
	CurseForge = "CurseForge"
	Official   = "Официальный Minecraft Launcher"
	Custom     = "Другой (укажу папку сам)"
)

var Launchers = []string{Prism, CurseForge, Official, Custom}

func home(parts ...string) string {
	base, _ := os.UserHomeDir()
	return filepath.Join(append([]string{base}, parts...)...)
}

// appData это %APPDATA% на Windows и Application Support на Mac
func appData(parts ...string) string {
	base, _ := os.UserConfigDir()
	return filepath.Join(append([]string{base}, parts...)...)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// GameDir возвращает папку игры для лаунчера и готовит профиль, если это возможно
func GameDir(launcher string, manifest *Manifest, custom string) (string, error) {
	switch launcher {
	case Prism:
		return preparePrism(manifest)
	case CurseForge:
		return curseForgeInstance()
	case Official:
		return prepareOfficial(manifest)
	default:
		if custom == "" {
			return "", errors.New("не выбрана папка сборки")
		}
		return custom, nil
	}
}

func preparePrism(manifest *Manifest) (string, error) {
	root := appData("PrismLauncher")
	if !exists(root) {
		return "", errors.New("Prism Launcher не найден, запусти его хотя бы один раз")
	}
	instance := filepath.Join(root, "instances", "Frostlight SMP")
	game := filepath.Join(instance, ".minecraft")
	if err := os.MkdirAll(game, 0o755); err != nil {
		return "", err
	}
	config := filepath.Join(instance, "instance.cfg")
	if !exists(config) {
		content := "[General]\nConfigVersion=1.2\nInstanceType=OneSix\nname=Frostlight SMP\nOverrideMemory=true\nMaxMemAlloc=6144\n"
		if err := os.WriteFile(config, []byte(content), 0o644); err != nil {
			return "", err
		}
	}
	// Версии игры и загрузчика обновляются вместе со сборкой
	pack := map[string]any{
		"formatVersion": 1,
		"components": []map[string]any{
			{"uid": "net.minecraft", "version": manifest.Minecraft, "important": true},
			{"uid": "net.neoforged", "version": manifest.NeoForge},
		},
	}
	data, err := json.MarshalIndent(pack, "", "  ")
	if err != nil {
		return "", err
	}
	return game, os.WriteFile(filepath.Join(instance, "mmc-pack.json"), data, 0o644)
}

var errImport = errors.New("нужен импорт в CurseForge")

func curseForgeInstance() (string, error) {
	roots := []string{home("curseforge", "minecraft", "Instances"), home("Documents", "curseforge", "minecraft", "Instances")}
	for _, root := range roots {
		for _, name := range []string{"Frostlight SMP", "Frostlight"} {
			if instance := filepath.Join(root, name); exists(instance) {
				return instance, nil
			}
		}
	}
	return "", errImport
}

func minecraftDir() string {
	if runtime.GOOS == "darwin" {
		return appData("minecraft")
	}
	return appData(".minecraft")
}

func findJava() (string, error) {
	name := "java"
	if runtime.GOOS == "windows" {
		name = "java.exe"
	}
	if path, err := exec.LookPath(name); err == nil && exec.Command(path, "-version").Run() == nil {
		return path, nil
	}
	// Java, которую уже скачал сам лаунчер
	roots := []string{filepath.Join(minecraftDir(), "runtime", "java-runtime-delta")}
	if runtime.GOOS == "windows" {
		roots = append(roots,
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Packages", "Microsoft.4297127D64EC6_8wekyb3d8bbwe", "LocalCache", "Local", "runtime", "java-runtime-delta"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Minecraft Launcher", "runtime", "java-runtime-delta"))
	}
	for _, root := range roots {
		for _, pattern := range []string{"*/*/bin/" + name, "*/*/jre.bundle/Contents/Home/bin/" + name} {
			if found, _ := filepath.Glob(filepath.Join(root, pattern)); len(found) > 0 {
				return found[0], nil
			}
		}
	}
	return "", errors.New("не найдена Java 21: запусти в лаунчере версию 1.21.1 один раз и повтори")
}

func prepareOfficial(manifest *Manifest) (string, error) {
	root := minecraftDir()
	profiles := filepath.Join(root, "launcher_profiles.json")
	data, err := os.ReadFile(profiles)
	if err != nil {
		return "", errors.New("официальный лаунчер не найден, запусти его хотя бы один раз и закрой")
	}
	version := "neoforge-" + manifest.NeoForge
	if !exists(filepath.Join(root, "versions", version)) {
		java, err := findJava()
		if err != nil {
			return "", err
		}
		url := fmt.Sprintf("https://maven.neoforged.net/releases/net/neoforged/neoforge/%[1]s/neoforge-%[1]s-installer.jar", manifest.NeoForge)
		installer, err := fetch(url)
		if err != nil {
			return "", err
		}
		temp := filepath.Join(os.TempDir(), "neoforge-"+manifest.NeoForge+"-installer.jar")
		if err := os.WriteFile(temp, installer, 0o644); err != nil {
			return "", err
		}
		defer os.Remove(temp)
		command := exec.Command(java, "-jar", temp, "--installClient", root)
		command.Dir = os.TempDir()
		hideWindow(command)
		if output, err := command.CombinedOutput(); err != nil {
			return "", fmt.Errorf("установка NeoForge не удалась: %w: %.300s", err, output)
		}
		// Установщик NeoForge сам дописывает профили, перечитываем
		if data, err = os.ReadFile(profiles); err != nil {
			return "", err
		}
	}
	game := filepath.Join(root, "frostlight")
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return "", err
	}
	list, ok := document["profiles"].(map[string]any)
	if !ok {
		list = map[string]any{}
		document["profiles"] = list
	}
	profile, ok := list["frostlight"].(map[string]any)
	if !ok {
		profile = map[string]any{
			"name": "Frostlight SMP", "type": "custom", "javaArgs": "-Xmx6G",
			"created": time.Now().UTC().Format(time.RFC3339), "icon": "Snow",
		}
		list["frostlight"] = profile
	}
	profile["gameDir"] = game
	profile["lastVersionId"] = version
	profile["lastUsed"] = time.Now().UTC().Format(time.RFC3339)
	updated, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(profiles+".before-frostlight", data, 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(profiles, updated, 0o600); err != nil {
		return "", err
	}
	return game, os.MkdirAll(game, 0o755)
}
