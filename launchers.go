package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Name: так называется профиль или версия у всех лаунчеров
const Name = "Frostlight SMP"

const (
	Prism      = "Prism Launcher"
	Freesm     = "Freesm Launcher"
	CurseForge = "CurseForge"
	Official   = "Официальный Minecraft Launcher"
	TLauncher  = "TLauncher"
	Custom     = "Другой"
)

var Launchers = []string{Prism, Freesm, CurseForge, TLauncher, Official, Custom}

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

// Target описывает, куда ставить и что сделать до и после копирования файлов.
// finish выполняется последним: пока он не прошёл, лаунчер не видит недоделанную версию.
type Target struct {
	Game    string
	prepare func(ctx context.Context) error
	finish  func() error
}

func nothing(context.Context) error { return nil }

// Locate находит место установки, но ничего на диске не меняет
func Locate(launcher string, manifest *Manifest, folder string) (*Target, error) {
	switch launcher {
	case Prism:
		return locatePrism(Prism, appData("PrismLauncher"), "prismlauncher.cfg", manifest)
	case Freesm:
		// Freesm это форк Prism: те же инстансы, но своя папка данных
		return locatePrism(Freesm, appData("FreesmLauncher"), "freesmlauncher.cfg", manifest)
	case CurseForge:
		game, err := curseForgeInstance()
		if err != nil {
			return nil, err
		}
		return &Target{game, nothing, func() error { return nil }}, nil
	case Official:
		return locateOfficial(manifest)
	default:
		root := FindRoot(folder)
		if root == "" {
			return nil, errors.New("не нашёл папку versions, выбери лаунчер заново")
		}
		return versionTarget(root, manifest), nil
	}
}

// FindRoot ищет папку, в которой лежит versions: в выбранной, выше неё или на несколько уровней глубже.
// Лаунчеры хранят её по-разному, например Minecraft/versions или Minecraft/game/versions.
func FindRoot(folder string) string {
	if folder == "" {
		return ""
	}
	folder = filepath.Clean(folder)
	for _, path := range []string{folder, filepath.Dir(folder)} {
		if strings.EqualFold(filepath.Base(path), "versions") {
			return filepath.Dir(path)
		}
	}
	skip := []string{"assets", "libraries", "mods", "saves", "config", "resourcepacks", "runtime", "logs", backupName}
	level := []string{folder}
	for range 4 {
		var deeper []string
		for _, path := range level {
			if info, err := os.Stat(filepath.Join(path, "versions")); err == nil && info.IsDir() {
				return path
			}
			entries, _ := os.ReadDir(path)
			for _, entry := range entries {
				name := strings.ToLower(entry.Name())
				if entry.IsDir() && !slices.Contains(skip, name) && !strings.HasPrefix(name, "frostlight-removed") {
					deeper = append(deeper, filepath.Join(path, entry.Name()))
				}
			}
		}
		level = deeper
	}
	return ""
}

// tlauncherRoot читает папку игры из настроек TLauncher или Legacy Launcher, у них общая папка .tlauncher.
// Если стоят оба, берём тот, которым пользовались последним.
func tlauncherRoot() string {
	folder := appData(".tlauncher")
	if runtime.GOOS == "darwin" {
		folder = appData("tlauncher")
	}
	var root string
	var latest time.Time
	for _, name := range []string{"tlauncher-2.0.properties", "legacy.properties"} {
		path := filepath.Join(folder, name)
		info, err := os.Stat(path)
		if err != nil || !info.ModTime().After(latest) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		game := unescapeProperty(iniValue(string(data), "minecraft.gamedir"))
		if game == "" {
			game = minecraftDir()
		}
		if !filepath.IsAbs(game) {
			continue
		}
		if found := FindRoot(game); found != "" {
			root, latest = found, info.ModTime()
		}
	}
	return root
}

// unescapeProperty разбирает значение из .properties: C\:\\Users и \u0413 вместо русских букв
func unescapeProperty(value string) string {
	var units []uint16
	for index := 0; index < len(value); {
		if value[index] == '\\' && index+1 < len(value) {
			if value[index+1] == 'u' && index+6 <= len(value) {
				if code, err := strconv.ParseUint(value[index+2:index+6], 16, 16); err == nil {
					units = append(units, uint16(code))
					index += 6
					continue
				}
			}
			index++
		}
		letter, size := utf8.DecodeRuneInString(value[index:])
		units = utf16.AppendRune(units, letter)
		index += size
	}
	return string(utf16.Decode(units))
}

// gameFolder повторяет правило Prism: .minecraft, только если рядом нет папки minecraft
func gameFolder(instance string) string {
	if plain := filepath.Join(instance, "minecraft"); exists(plain) {
		return plain
	}
	return filepath.Join(instance, ".minecraft")
}

// findInstance ищет уже установленную сборку, даже если папку переименовали или перенесли из другого лаунчера
func findInstance(instances string) string {
	usual := filepath.Join(instances, Name)
	if ReadState(gameFolder(usual)).Version != "" {
		return usual
	}
	entries, _ := os.ReadDir(instances)
	for _, entry := range entries {
		if instance := filepath.Join(instances, entry.Name()); ReadState(gameFolder(instance)).Version != "" {
			return instance
		}
	}
	return usual
}

func locatePrism(launcher, root, config string, manifest *Manifest) (*Target, error) {
	if !exists(root) {
		return nil, errors.New(launcher + " не найден. Запусти его хотя бы один раз и повтори")
	}
	instances := filepath.Join(root, "instances")
	if data, err := os.ReadFile(filepath.Join(root, config)); err == nil {
		if custom := iniValue(string(data), "InstanceDir"); custom != "" {
			if !filepath.IsAbs(custom) {
				custom = filepath.Join(root, custom)
			}
			instances = custom
		}
	}
	instance := findInstance(instances)
	finish := func() error {
		config := filepath.Join(instance, "instance.cfg")
		if !exists(config) {
			content := "[General]\nConfigVersion=1.2\nInstanceType=OneSix\nname=" + Name + "\nOverrideMemory=true\nMaxMemAlloc=6144\n"
			if err := os.WriteFile(config, []byte(content), 0o644); err != nil {
				return err
			}
		}
		// Версии игры и загрузчика обновляются вместе со сборкой
		return writeJSON(filepath.Join(instance, "mmc-pack.json"), map[string]any{
			"formatVersion": 1,
			"components": []map[string]any{
				{"uid": "net.minecraft", "version": manifest.Minecraft, "important": true},
				{"uid": "net.neoforged", "version": manifest.NeoForge},
			},
		}, 0o644)
	}
	return &Target{gameFolder(instance), nothing, finish}, nil
}

func readJSON(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var document map[string]any
	return document, json.Unmarshal(data, &document)
}

func writeJSON(path string, value any, mode os.FileMode) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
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

func javaName() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}

// findJava ищет Java 21 от лаунчера, а если её нет, скачивает Temurin в свою папку
func findJava(ctx context.Context, root string) (string, error) {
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
	data, err := fetch(ctx, fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/21/ga/%s/%s/jre/hotspot/normal/eclipse", system, arch))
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

// installNeoForge ставит загрузчик официальным установщиком. Метка появляется только после успеха,
// поэтому прерванная установка в следующий раз пройдёт заново.
func installNeoForge(ctx context.Context, root string, manifest *Manifest) error {
	folder := filepath.Join(root, "versions", "neoforge-"+manifest.NeoForge)
	marker := filepath.Join(folder, ".frostlight-ok")
	if exists(marker) && exists(filepath.Join(folder, filepath.Base(folder)+".json")) {
		return nil
	}
	java, err := findJava(ctx, root)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("https://maven.neoforged.net/releases/net/neoforged/neoforge/%[1]s/neoforge-%[1]s-installer.jar", manifest.NeoForge)
	installer, err := fetch(ctx, url)
	if err != nil {
		return err
	}
	temp := filepath.Join(os.TempDir(), "neoforge-"+manifest.NeoForge+"-installer.jar")
	if err := os.WriteFile(temp, installer, 0o644); err != nil {
		return err
	}
	defer os.Remove(temp)
	// Установщик NeoForge требует этот файл, даже если лаунчер им не пользуется
	profiles := filepath.Join(root, "launcher_profiles.json")
	if !exists(profiles) {
		if err := os.WriteFile(profiles, []byte(`{"profiles":{}}`), 0o600); err != nil {
			return err
		}
	}
	command := exec.CommandContext(ctx, java, "-jar", temp, "--installClient", root)
	command.Dir = os.TempDir()
	hideWindow(command)
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("установка NeoForge не удалась: %w: %s", err, output[max(0, len(output)-400):])
	}
	return os.WriteFile(marker, nil, 0o644)
}

// versionTarget: отдельная версия versions/Frostlight SMP, она же папка игры
func versionTarget(root string, manifest *Manifest) *Target {
	return &Target{
		Game:    filepath.Join(root, "versions", Name),
		prepare: func(ctx context.Context) error { return installNeoForge(ctx, root, manifest) },
		finish:  func() error { return writeVersion(root, manifest) },
	}
}

// writeVersion собирает самостоятельную версию из ванильной и NeoForge. Папка игры записана прямо в ней,
// поэтому моды подхватятся при любых настройках лаунчера, а чужие моды в неё не попадут.
func writeVersion(root string, manifest *Manifest) error {
	base := "neoforge-" + manifest.NeoForge
	result, err := readJSON(filepath.Join(root, "versions", manifest.Minecraft, manifest.Minecraft+".json"))
	if err != nil {
		return err
	}
	loader, err := readJSON(filepath.Join(root, "versions", base, base+".json"))
	if err != nil {
		return err
	}
	game := filepath.Join(root, "versions", Name)
	list := func(document map[string]any, keys ...string) []any {
		for _, key := range keys[:len(keys)-1] {
			document, _ = document[key].(map[string]any)
		}
		values, _ := document[keys[len(keys)-1]].([]any)
		return values
	}
	seen := map[any]bool{}
	var libraries []any
	for _, library := range slices.Concat(list(loader, "libraries"), list(result, "libraries")) {
		name := library.(map[string]any)["name"]
		if !seen[name] {
			seen[name] = true
			libraries = append(libraries, library)
		}
	}
	gameArguments := slices.Concat(list(result, "arguments", "game"), list(loader, "arguments", "game"))
	for index, argument := range gameArguments {
		if argument == "${game_directory}" {
			gameArguments[index] = game
		}
	}
	result["arguments"] = map[string]any{
		"game": gameArguments,
		"jvm":  slices.Concat(list(result, "arguments", "jvm"), list(loader, "arguments", "jvm")),
	}
	result["libraries"] = libraries
	for _, key := range []string{"mainClass", "type", "time", "releaseTime"} {
		if value, ok := loader[key]; ok {
			result[key] = value
		}
	}
	result["id"] = Name
	return writeJSON(filepath.Join(game, Name+".json"), result, 0o644)
}

// addProfile добавляет в официальный лаунчер отдельный профиль со своей папкой игры
func addProfile(path, game string) error {
	document, err := readJSON(path)
	if err != nil {
		return err
	}
	before, err := os.ReadFile(path)
	if err != nil {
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
	if err := os.WriteFile(path+".before-frostlight", before, 0o600); err != nil {
		return err
	}
	return writeJSON(path, document, 0o600)
}

func locateOfficial(manifest *Manifest) (*Target, error) {
	root := minecraftDir()
	// Лаунчер из Microsoft Store хранит профили в отдельном файле
	var profiles []string
	for _, name := range []string{"launcher_profiles.json", "launcher_profiles_microsoft_store.json"} {
		if path := filepath.Join(root, name); exists(path) {
			profiles = append(profiles, path)
		}
	}
	if len(profiles) == 0 {
		return nil, errors.New("официальный лаунчер не найден. Запусти его хотя бы один раз и повтори")
	}
	target := versionTarget(root, manifest)
	target.finish = func() error {
		if err := writeVersion(root, manifest); err != nil {
			return err
		}
		for _, path := range profiles {
			if err := addProfile(path, target.Game); err != nil {
				return err
			}
		}
		return nil
	}
	return target, nil
}
