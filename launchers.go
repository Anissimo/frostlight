package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Name: так называется профиль или версия у всех лаунчеров
const Name = "Frostlight SMP"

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
		// Папка Minecraft целиком: не мусорим в корне, а делаем отдельную версию
		if isMinecraftRoot(custom) {
			return prepareVersion(custom, manifest)
		}
		return custom, nil
	}
}

func preparePrism(manifest *Manifest) (string, error) {
	root := appData("PrismLauncher")
	if !exists(root) {
		return "", errors.New("Prism Launcher не найден, запусти его хотя бы один раз")
	}
	instances := filepath.Join(root, "instances")
	if data, err := os.ReadFile(filepath.Join(root, "prismlauncher.cfg")); err == nil {
		if custom := iniValue(string(data), "InstanceDir"); custom != "" {
			if !filepath.IsAbs(custom) {
				custom = filepath.Join(root, custom)
			}
			instances = custom
		}
	}
	instance := filepath.Join(instances, Name)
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

func iniValue(content, key string) string {
	for _, line := range strings.Split(content, "\n") {
		if value, found := strings.CutPrefix(strings.TrimSpace(line), key+"="); found {
			return value
		}
	}
	return ""
}

// curseForgeRoot читает папку Minecraft, которую человек выбрал в настройках CurseForge
func curseForgeRoot(storage []byte) string {
	var document map[string]any
	if json.Unmarshal(storage, &document) != nil {
		return ""
	}
	settings := document["minecraft-settings"]
	if text, ok := settings.(string); ok {
		var parsed map[string]any
		if json.Unmarshal([]byte(text), &parsed) != nil {
			return ""
		}
		settings = parsed
	}
	values, _ := settings.(map[string]any)
	root, _ := values["minecraftRoot"].(string)
	return root
}

func curseForgeInstance() (string, error) {
	roots := []string{home("curseforge", "minecraft"), home("Documents", "curseforge", "minecraft")}
	if data, err := os.ReadFile(appData("CurseForge", "storage.json")); err == nil {
		if root := curseForgeRoot(data); root != "" {
			roots = append([]string{root}, roots...)
		}
	}
	for _, root := range roots {
		for _, name := range []string{Name, "Frostlight"} {
			if instance := filepath.Join(root, "Instances", name); exists(instance) {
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

func isMinecraftRoot(folder string) bool {
	return exists(filepath.Join(folder, "versions")) || exists(filepath.Join(folder, "launcher_profiles.json"))
}

func javaName() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}

// findJava ищет Java 21 от лаунчера, а если её нет, скачивает Temurin в свою папку
func findJava(root string) (string, error) {
	own := appData("Frostlight", "java")
	runtimes := []string{filepath.Join(root, "runtime", "java-runtime-delta"), filepath.Join(minecraftDir(), "runtime", "java-runtime-delta")}
	if runtime.GOOS == "windows" {
		runtimes = append(runtimes,
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Packages", "Microsoft.4297127D64EC6_8wekyb3d8bbwe", "LocalCache", "Local", "runtime", "java-runtime-delta"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Minecraft Launcher", "runtime", "java-runtime-delta"))
	}
	var patterns []string
	for _, folder := range runtimes {
		patterns = append(patterns, filepath.Join(folder, "*", "*", "bin", javaName()), filepath.Join(folder, "*", "*", "jre.bundle", "Contents", "Home", "bin", javaName()))
	}
	downloaded := []string{filepath.Join(own, "*", "bin", javaName()), filepath.Join(own, "*", "Contents", "Home", "bin", javaName())}
	for _, pattern := range append(patterns, downloaded...) {
		if found, _ := filepath.Glob(pattern); len(found) > 0 {
			return found[0], nil
		}
	}
	system, arch := "windows", "x64"
	if runtime.GOOS == "darwin" {
		system = "mac"
	}
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	data, err := fetch(fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/21/ga/%s/%s/jre/hotspot/normal/eclipse", system, arch))
	if err != nil {
		return "", fmt.Errorf("не удалось скачать Java: %w", err)
	}
	if err := os.MkdirAll(own, 0o755); err != nil {
		return "", err
	}
	archive := filepath.Join(own, "jre.archive")
	if err := os.WriteFile(archive, data, 0o644); err != nil {
		return "", err
	}
	defer os.Remove(archive)
	// tar есть и в Mac, и в Windows 10+, причём открывает и zip
	tar := "tar"
	if runtime.GOOS == "windows" {
		tar = filepath.Join(os.Getenv("SystemRoot"), "System32", "tar.exe")
	}
	command := exec.Command(tar, "-xf", archive, "-C", own)
	hideWindow(command)
	if output, err := command.CombinedOutput(); err != nil {
		return "", fmt.Errorf("не удалось распаковать Java: %w: %.200s", err, output)
	}
	for _, pattern := range downloaded {
		if found, _ := filepath.Glob(pattern); len(found) > 0 {
			return found[0], nil
		}
	}
	return "", errors.New("Java скачалась, но не найдена")
}

func installNeoForge(root string, manifest *Manifest) error {
	version := "neoforge-" + manifest.NeoForge
	if exists(filepath.Join(root, "versions", version, version+".json")) {
		return nil
	}
	// Установщик NeoForge требует этот файл, даже если лаунчер им не пользуется
	profiles := filepath.Join(root, "launcher_profiles.json")
	if !exists(profiles) {
		if err := os.WriteFile(profiles, []byte(`{"profiles":{}}`), 0o600); err != nil {
			return err
		}
	}
	java, err := findJava(root)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("https://maven.neoforged.net/releases/net/neoforged/neoforge/%[1]s/neoforge-%[1]s-installer.jar", manifest.NeoForge)
	installer, err := fetch(url)
	if err != nil {
		return err
	}
	temp := filepath.Join(os.TempDir(), "neoforge-"+manifest.NeoForge+"-installer.jar")
	if err := os.WriteFile(temp, installer, 0o644); err != nil {
		return err
	}
	defer os.Remove(temp)
	command := exec.Command(java, "-jar", temp, "--installClient", root)
	command.Dir = os.TempDir()
	hideWindow(command)
	if output, err := command.CombinedOutput(); err != nil {
		tail := output[max(0, len(output)-400):]
		return fmt.Errorf("установка NeoForge не удалась: %w: %s", err, tail)
	}
	return nil
}

// prepareVersion создаёт отдельную версию versions/Frostlight SMP, она же папка игры
func prepareVersion(root string, manifest *Manifest) (string, error) {
	if err := installNeoForge(root, manifest); err != nil {
		return "", err
	}
	base := "neoforge-" + manifest.NeoForge
	data, err := os.ReadFile(filepath.Join(root, "versions", base, base+".json"))
	if err != nil {
		return "", err
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return "", err
	}
	document["id"] = Name
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return "", err
	}
	folder := filepath.Join(root, "versions", Name)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	return folder, os.WriteFile(filepath.Join(folder, Name+".json"), encoded, 0o644)
}

// addProfile добавляет в официальный лаунчер отдельный профиль со своей папкой игры
func addProfile(path, game string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return err
	}
	list, ok := document["profiles"].(map[string]any)
	if !ok {
		list = map[string]any{}
		document["profiles"] = list
	}
	profile, ok := list["frostlight"].(map[string]any)
	if !ok {
		profile = map[string]any{
			"name": Name, "type": "custom", "javaArgs": "-Xmx6G",
			"created": time.Now().UTC().Format(time.RFC3339), "icon": "Snow",
		}
		list["frostlight"] = profile
	}
	profile["gameDir"] = game
	profile["lastVersionId"] = Name
	profile["lastUsed"] = time.Now().UTC().Format(time.RFC3339)
	updated, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".before-frostlight", data, 0o600); err != nil {
		return err
	}
	return os.WriteFile(path, updated, 0o600)
}

func prepareOfficial(manifest *Manifest) (string, error) {
	root := minecraftDir()
	// Лаунчер из Microsoft Store хранит профили в отдельном файле
	names := []string{"launcher_profiles.json", "launcher_profiles_microsoft_store.json"}
	if !exists(filepath.Join(root, names[0])) && !exists(filepath.Join(root, names[1])) {
		return "", errors.New("официальный лаунчер не найден, запусти его хотя бы один раз и закрой")
	}
	game, err := prepareVersion(root, manifest)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		if path := filepath.Join(root, name); exists(path) {
			if err := addProfile(path, game); err != nil {
				return "", err
			}
		}
	}
	return game, nil
}
