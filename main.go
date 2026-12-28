package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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
	version     = "1.3.0"
	manifestURL = ""
)

const (
	title = "Frostlight"
	// На этом адресе работающая программа узнаёт, что её запустили второй раз
	instanceAddress = "127.0.0.1:47625"
	greeting        = "frostlight\n"
)

type option struct{ Label, Note string }

// Settings сохраняются только после удачной установки или когда ждём импорт в CurseForge
type Settings struct {
	Launcher string `json:"launcher"`
	Folder   string `json:"folder"`
	Game     string `json:"game"` // куда поставили в последний раз
}

var (
	settings Settings
	busy     sync.Mutex
	menu     struct{ status, install, server, launcher, folder, check *systray.MenuItem }

	// app отменяется при выходе: закрывает открытое окно и останавливает скачивание
	app, stopApp = context.WithCancel(context.Background())

	errClosed = errors.New("человек закрыл окно")
	errOther  = errors.New("человек передумал насчёт лаунчера")
)

func settingsPath() string { return appData("Frostlight", "settings.json") }

func loadSettings() {
	if data, err := os.ReadFile(settingsPath()); err == nil {
		_ = json.Unmarshal(data, &settings)
	}
	// Сборку удалили или её ставил старый установщик, который клал файлы прямо в выбранную папку
	misplaced := settings.Launcher == Custom && filepath.Base(settings.Game) != Name
	if settings.Game != "" && (misplaced || ReadState(settings.Game).Version == "") {
		settings = Settings{}
	}
}

func saveSettings(next Settings) error {
	settings = next
	if err := os.MkdirAll(filepath.Dir(settingsPath()), 0o755); err != nil {
		return err
	}
	return writeJSON(settingsPath(), settings, 0o644)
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

func pickLauncher() (Settings, error) {
	notes := map[string]string{
		TLauncher: "И Legacy Launcher тоже",
		Custom:    "Дальше нужно будет показать папку Minecraft этого лаунчера",
	}
	var options []option
	for _, launcher := range Launchers {
		options = append(options, option{launcher, notes[launcher]})
	}
	index := choose(app, "Каким лаунчером ты играешь?",
		"Сборка появится в нём отдельной версией «"+Name+"». Твои версии, моды и миры не изменятся.",
		options...)
	if index < 0 {
		return Settings{}, errClosed
	}
	next := Settings{Launcher: Launchers[index]}
	if next.Launcher == TLauncher {
		next.Folder = tlauncherRoot() // не нашли: человек покажет папку сам
	}
	for (next.Launcher == Custom || next.Launcher == TLauncher) && next.Folder == "" {
		folder, err := zenity.SelectFile(zenity.Context(app), zenity.Directory(), zenity.Title("Папка Minecraft твоего лаунчера"))
		if err != nil {
			return Settings{}, errClosed
		}
		next.Folder = FindRoot(folder)
		if next.Folder == "" && choose(app, "Здесь нет версий Minecraft",
			"В папке должна быть подпапка versions. Обычно путь к папке написан в настройках лаунчера. Если лаунчер новый, сначала запусти в нём любую версию.",
			option{"Выбрать другую папку", ""}) < 0 {
			return Settings{}, errClosed
		}
	}
	return next, nil
}

// locate находит место установки, а для CurseForge ещё и ждёт, пока человек импортирует профиль
func locate(next Settings, manifest *Manifest) (*Target, error) {
	downloaded := false
	for {
		target, err := Locate(next.Launcher, manifest, next.Folder)
		if !errors.Is(err, errImport) {
			return target, err
		}
		if err := saveSettings(next); err != nil {
			return nil, err
		}
		steps := "1. Скачай файл сборки\n2. В CurseForge: Create Custom Profile, затем Import, и выбери этот файл\n3. Вернись сюда"
		heading := "Нужно один раз импортировать профиль"
		if downloaded {
			heading = "Жду профиль «" + Name + "» в CurseForge"
		}
		switch choose(app, heading, steps, option{"Скачать файл сборки", ""}, option{"Уже импортировал, продолжить", ""}, option{"Выбрать другой лаунчер", ""}) {
		case 0:
			downloaded = true
			if err := openURL(manifest.CurseForgeZip); err != nil {
				return nil, err
			}
		case 1:
			downloaded = true
		case 2:
			return nil, errOther
		default:
			return nil, errClosed
		}
	}
}

// deploy ставит сборку. Версия появляется в лаунчере только в самом конце, отмена её не оставляет.
func deploy(ctx context.Context, target *Target, manifest *Manifest, report func(text string, percent int)) error {
	report("Готовлю NeoForge. Первый раз это пара минут.", -1)
	if err := target.prepare(ctx); err != nil {
		return err
	}
	report("Проверяю файлы", -1)
	err := Apply(ctx, target.Game, manifest, func(done, total int) {
		report(fmt.Sprintf("Скачано файлов: %d из %d", done, total), done*100/total)
	})
	if err != nil {
		return err
	}
	return target.finish()
}

func install(change bool) error {
	next := settings
	if change || next.Launcher == "" {
		var err error
		if next, err = pickLauncher(); err != nil {
			return err
		}
	}
	manifest, err := LoadManifest(app, source())
	if err != nil {
		return err
	}
	if manifest.Installer != "" && manifest.Installer != version {
		switch choose(app, "Вышел новый установщик", "У тебя "+version+", новый "+manifest.Installer+".",
			option{"Скачать новый", ""}, option{"Продолжить с этим", ""}) {
		case 0:
			return openURL(manifest.InstallerPage)
		case -1:
			return errClosed
		}
	}
	target, err := locate(next, manifest)
	if errors.Is(err, errOther) {
		return install(true)
	}
	if err != nil {
		return err
	}
	previous := ReadState(target.Game).Version
	err = progress(app, "Ставлю Frostlight "+manifest.Version, func(ctx context.Context, report func(string, int)) error {
		return deploy(ctx, target, manifest, report)
	})
	if err != nil {
		return err
	}
	next.Game = target.Game
	if err := saveSettings(next); err != nil {
		return err
	}
	refresh()
	if previous != "" {
		choose(app, "Сборка "+manifest.Version+" на месте", "Можно запускать «"+Name+"» в лаунчере.")
		return nil
	}
	where := "версию"
	if next.Launcher != Custom && next.Launcher != TLauncher {
		where = "профиль"
	}
	if choose(app, "Готово", "Перезапусти лаунчер и выбери "+where+" «"+Name+"».\n\n"+trayHint(),
		option{"Подключиться к серверу", "Нужно один раз, чтобы сервер был виден"}) == 0 {
		return withRetry(connect)
	}
	return nil
}

// trayHint объясняет, где искать меню: окна у программы нет
func trayHint() string {
	if runtime.GOOS == "darwin" {
		return "Обновления и подключение к серверу: синяя снежинка в строке меню сверху."
	}
	return "Обновления и подключение к серверу: синяя снежинка возле часов. Если её не видно, нажми стрелку ^."
}

func connect() error {
	manifest, err := LoadManifest(app, source())
	if err != nil {
		return err
	}
	if tailscalePath() == "" {
		if choose(app, "Для сервера нужен Tailscale", "Это бесплатная защищённая сеть, через неё виден наш сервер.",
			option{"Поставить Tailscale", "Откроется его официальный установщик"}) < 0 {
			return errClosed
		}
		err := progress(app, "Ставлю Tailscale", func(ctx context.Context, report func(string, int)) error {
			report("Скачиваю установщик", -1)
			if err := installTailscale(ctx); err != nil {
				return err
			}
			report("Пройди установку Tailscale, я подожду и продолжу сам", -1)
			return waitFor(ctx, tailscaleReady)
		})
		if err != nil {
			return err
		}
	}
	path := tailscalePath()
	if !tailscaleRunning(path) {
		if choose(app, "Осталось войти в Tailscale", "Подойдёт аккаунт Google, Microsoft, Apple или GitHub.",
			option{"Открыть вход в браузере", ""}) < 0 {
			return errClosed
		}
		err := progress(app, "Вход в Tailscale", func(ctx context.Context, report func(string, int)) error {
			report("Войди в браузере, я подожду и продолжу сам", -1)
			return tailscaleLogin(ctx, path)
		})
		if err != nil {
			return err
		}
	}
	for !serverVisible(manifest.Server) {
		if choose(app, "Нужно приглашение", "Напиши Грише email, с которым вошёл в Tailscale. Он пришлёт ссылку, открой её и прими приглашение.",
			option{"Проверить ещё раз", ""}) < 0 {
			return errClosed
		}
	}
	choose(app, "Сервер виден", "Он уже есть в списке серверов в игре. Первый вход: /reg пароль пароль, потом /log пароль.")
	return nil
}

func openFolder() error {
	if runtime.GOOS == "windows" {
		return exec.Command("explorer", settings.Game).Start()
	}
	return exec.Command("open", settings.Game).Start()
}

// refresh показывает в меню, что сейчас можно сделать. На диске ничего не меняет.
func refresh() {
	installed := ""
	if settings.Game != "" {
		installed = ReadState(settings.Game).Version
	}
	if installed == "" {
		menu.folder.Disable()
	} else {
		menu.folder.Enable()
	}
	manifest, err := LoadManifest(app, source())
	switch {
	case err != nil:
		menu.status.SetTitle("Нет связи с GitHub")
	case installed == "":
		menu.status.SetTitle("Сборка не установлена")
		menu.install.SetTitle("Установить " + manifest.Version)
	case installed == manifest.Version:
		menu.status.SetTitle("Сборка " + installed + ", обновлений нет")
		menu.install.SetTitle("Проверить и починить файлы")
	default:
		menu.status.SetTitle("Есть обновление " + installed + " → " + manifest.Version)
		menu.install.SetTitle("Обновить до " + manifest.Version)
	}
}

// run не даёт открыть два окна сразу и предлагает повтор при ошибке. Закрытое окно ошибкой не считается.
func run(action func() error) error {
	if !busy.TryLock() {
		return nil
	}
	defer busy.Unlock()
	items := []*systray.MenuItem{menu.install, menu.server, menu.launcher, menu.check}
	for _, item := range items {
		item.Disable()
	}
	defer func() {
		for _, item := range items {
			item.Enable()
		}
	}()
	return withRetry(action)
}

func withRetry(action func() error) error {
	for {
		err := action()
		if err == nil || errors.Is(err, errClosed) || errors.Is(err, context.Canceled) {
			return err
		}
		if choose(app, "Не получилось", err.Error(), option{"Попробовать ещё раз", ""}) < 0 {
			return err
		}
	}
}

func quit() {
	stopApp()
	busy.Lock() // ждём, пока закончится запись файлов
	systray.Quit()
}

func ready() {
	setIcon()
	systray.SetTooltip(title)
	menu.status = systray.AddMenuItem("Проверяю обновления", "")
	menu.status.Disable()
	systray.AddSeparator()
	menu.install = systray.AddMenuItem("Установить", "")
	menu.server = systray.AddMenuItem("Подключиться к серверу", "")
	menu.launcher = systray.AddMenuItem("Сменить лаунчер", "")
	menu.folder = systray.AddMenuItem("Открыть папку сборки", "")
	menu.check = systray.AddMenuItem("Проверить обновления", "")
	systray.AddSeparator()
	exit := systray.AddMenuItem("Выход ("+version+")", "")

	go func() {
		if settings.Game == "" {
			// Закрыл установку на любом шаге: ничего не осталось, программа тоже закрывается
			if run(func() error { return install(false) }) != nil && settings.Game == "" {
				quit()
				return
			}
		}
		refresh()
		for range time.Tick(6 * time.Hour) {
			refresh()
		}
	}()
	go func() {
		for {
			select {
			case <-menu.install.ClickedCh:
				go run(func() error { return install(false) })
			case <-menu.server.ClickedCh:
				go run(connect)
			case <-menu.launcher.ClickedCh:
				go run(func() error { return install(true) })
			case <-menu.folder.ClickedCh:
				go run(openFolder)
			case <-menu.check.ClickedCh:
				go refresh()
			case <-exit.ClickedCh:
				go quit()
			}
		}
	}()
}

// alreadyRunning сообщает работающей копии о втором запуске
func alreadyRunning() bool {
	conn, err := net.DialTimeout("tcp", instanceAddress, time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	answer, _ := bufio.NewReader(conn).ReadString('\n')
	return answer == greeting
}

func serveInstance() {
	listener, err := net.Listen("tcp", instanceAddress)
	if err != nil {
		return
	}
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_, _ = conn.Write([]byte(greeting))
		_ = conn.Close()
		go run(func() error {
			choose(app, "Frostlight уже запущен", trayHint())
			return nil
		})
	}
}

func main() {
	if alreadyRunning() {
		return
	}
	loadSettings()
	systray.Run(func() {
		ready()
		go serveInstance()
	}, nil)
}
