package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"fyne.io/systray"
	"github.com/ncruces/zenity"
)

// Задаются при сборке через -ldflags
var (
	version     = "1.0.0"
	manifestURL = ""
)

const title = "Frostlight"

type Settings struct {
	Launcher string `json:"launcher"`
	Folder   string `json:"folder"`
	Game     string `json:"game"` // куда поставили в последний раз
}

var (
	settings Settings
	busy     sync.Mutex
	status   *systray.MenuItem
)

func settingsPath() string { return appData("Frostlight", "settings.json") }

func loadSettings() {
	if data, err := os.ReadFile(settingsPath()); err == nil {
		_ = json.Unmarshal(data, &settings)
	}
}

func saveSettings() {
	data, _ := json.Marshal(settings)
	_ = os.MkdirAll(filepath.Dir(settingsPath()), 0o755)
	_ = os.WriteFile(settingsPath(), data, 0o644)
}

func source() string {
	if url := os.Getenv("FROSTLIGHT_MANIFEST"); url != "" {
		return url
	}
	return manifestURL
}

func openURL(url string) error {
	if runtime.GOOS == "windows" {
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
	return exec.Command("open", url).Start()
}

func info(text string) { _ = zenity.Info(text, zenity.Title(title)) }

func ask(text, yes string) bool {
	return zenity.Question(text, zenity.Title(title), zenity.OKLabel(yes), zenity.CancelLabel("Потом")) == nil
}

func chooseLauncher() bool {
	choice, err := zenity.List("Каким лаунчером ты играешь?", Launchers, zenity.Title(title), zenity.DisallowEmpty())
	if err != nil {
		return false
	}
	if choice == Custom {
		folder, err := zenity.SelectFile(zenity.Directory(), zenity.Title("Папка игры для сборки (пустая или прошлая установка)"))
		if err != nil {
			return false
		}
		settings.Folder = folder
	}
	settings.Launcher = choice
	settings.Game = ""
	saveSettings()
	return true
}

func install() error {
	if settings.Launcher == "" && !chooseLauncher() {
		return nil
	}
	manifest, err := LoadManifest(source())
	if err != nil {
		return err
	}
	if manifest.Installer != "" && manifest.Installer != version &&
		ask("Есть новая версия установщика "+manifest.Installer+". Открыть страницу загрузки?", "Открыть") {
		return openURL(manifest.InstallerPage)
	}
	if !ask("Поставить сборку "+manifest.Version+" для "+settings.Launcher+"?\n\nЗакрой игру перед продолжением. Миры и личные настройки не трогаются.", "Поставить") {
		return nil
	}
	game, err := GameDir(settings.Launcher, manifest, settings.Folder)
	if errors.Is(err, errImport) {
		if ask("Профиля ещё нет. Открою файл сборки для скачивания: в CurseForge нажми Create Custom Profile, затем Import и выбери его. После импорта нажми здесь «Установить или обновить» ещё раз.", "Скачать") {
			return openURL(manifest.CurseForgeZip)
		}
		return nil
	}
	if err != nil {
		return err
	}
	dialog, err := zenity.Progress(zenity.Title(title), zenity.NoCancel())
	if err != nil {
		return err
	}
	err = Apply(game, manifest, func(done, total int) {
		_ = dialog.Text(fmt.Sprintf("Файл %d из %d", done, total))
		_ = dialog.Value(done * 100 / max(total, 1))
	})
	_ = dialog.Close()
	if err != nil {
		return err
	}
	settings.Game = game
	saveSettings()
	info("Готово, версия " + manifest.Version + ". Запускай игру через " + settings.Launcher + ".")
	refresh()
	return nil
}

func connect() error {
	manifest, err := LoadManifest(source())
	if err != nil {
		return err
	}
	path := tailscalePath()
	if path == "" {
		if !ask("Для входа на сервер нужен Tailscale, это бесплатная защищённая сеть. Поставить?", "Поставить") {
			return nil
		}
		if err := installTailscale(); err != nil {
			return err
		}
		info("Заверши установку Tailscale и снова нажми «Подключиться к серверу».")
		return nil
	}
	if !tailscaleRunning(path) {
		if !ask("Сейчас откроется сайт Tailscale: войди или зарегистрируйся (Google, Microsoft, Apple, GitHub).", "Открыть") {
			return nil
		}
		if err := tailscaleLogin(path); err != nil {
			return err
		}
	}
	if serverVisible(manifest.Server) {
		info("Сервер виден. Можно играть.")
		return nil
	}
	info("Tailscale работает, но сервер пока не виден. Напиши Грише свой email в Tailscale, он пришлёт приглашение. Открой его, прими и нажми эту кнопку ещё раз.")
	return nil
}

func openFolder() error {
	if settings.Game == "" || !exists(settings.Game) {
		return errors.New("сборка ещё не установлена")
	}
	if runtime.GOOS == "windows" {
		return exec.Command("explorer", settings.Game).Start()
	}
	return exec.Command("open", settings.Game).Start()
}

// refresh показывает в меню, есть ли новая версия сборки. Ничего не меняет на диске.
func refresh() {
	manifest, err := LoadManifest(source())
	if err != nil {
		status.SetTitle("Нет связи с обновлениями")
		return
	}
	installed := ""
	if settings.Game != "" {
		installed = ReadState(settings.Game).Version
	}
	switch installed {
	case manifest.Version:
		status.SetTitle("Сборка " + installed + ", обновлений нет")
	case "":
		status.SetTitle("Доступна сборка " + manifest.Version)
	default:
		status.SetTitle("Обновление: " + installed + " → " + manifest.Version)
	}
}

func run(action func() error) {
	if !busy.TryLock() {
		return
	}
	defer busy.Unlock()
	if err := action(); err != nil {
		_ = zenity.Error(err.Error(), zenity.Title(title))
	}
}

// snowflake рисует значок для трея. Windows ждёт ICO, поэтому PNG заворачивается в него.
func snowflake() []byte {
	const size = 32
	canvas := image.NewNRGBA(image.Rect(0, 0, size, size))
	blue := color.NRGBA{R: 90, G: 180, B: 255, A: 255}
	for arm := range 6 {
		angle := float64(arm) * math.Pi / 3
		for step := 0.0; step < 14; step += 0.25 {
			x, y := 15.5+step*math.Cos(angle), 15.5+step*math.Sin(angle)
			for dx := range 2 {
				for dy := range 2 {
					canvas.Set(int(x)+dx, int(y)+dy, blue)
				}
			}
		}
	}
	var picture bytes.Buffer
	_ = png.Encode(&picture, canvas)
	if runtime.GOOS != "windows" {
		return picture.Bytes()
	}
	var icon bytes.Buffer
	_ = binary.Write(&icon, binary.LittleEndian, []any{
		uint16(0), uint16(1), uint16(1),
		uint8(size), uint8(size), uint8(0), uint8(0), uint16(1), uint16(32),
		uint32(picture.Len()), uint32(22),
	})
	icon.Write(picture.Bytes())
	return icon.Bytes()
}

func ready() {
	systray.SetIcon(snowflake())
	systray.SetTooltip(title)
	status = systray.AddMenuItem("Проверяю обновления", "")
	status.Disable()
	systray.AddSeparator()
	update := systray.AddMenuItem("Установить или обновить", "")
	server := systray.AddMenuItem("Подключиться к серверу", "")
	launcher := systray.AddMenuItem("Сменить лаунчер", "")
	folder := systray.AddMenuItem("Открыть папку сборки", "")
	check := systray.AddMenuItem("Проверить обновления", "")
	systray.AddSeparator()
	quit := systray.AddMenuItem("Выход ("+version+")", "")

	go func() {
		refresh()
		// Первый запуск проводит по шагам без поиска значка в трее
		if settings.Launcher == "" {
			run(func() error {
				if err := install(); err != nil {
					return err
				}
				return connect()
			})
		}
		for range time.Tick(6 * time.Hour) {
			refresh()
		}
	}()
	go func() {
		for {
			select {
			case <-update.ClickedCh:
				go run(install)
			case <-server.ClickedCh:
				go run(connect)
			case <-launcher.ClickedCh:
				go run(func() error {
					if chooseLauncher() {
						refresh()
					}
					return nil
				})
			case <-folder.ClickedCh:
				go run(openFolder)
			case <-check.ClickedCh:
				go refresh()
			case <-quit.ClickedCh:
				systray.Quit()
			}
		}
	}()
}

func main() {
	loadSettings()
	systray.Run(ready, nil)
}
