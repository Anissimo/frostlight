package main

import (
	"context"
	"encoding/binary"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
)

func setIcon() { systray.SetIcon(ico(snowflake())) }

func hideWindow(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// Окна сделаны через TaskDialog: без стандартной иконки он не издаёт системный звук, в отличие от MessageBox
var (
	taskDialogIndirect  = windows.NewLazySystemDLL("comctl32.dll").NewProc("TaskDialogIndirect")
	user32              = windows.NewLazySystemDLL("user32.dll")
	sendMessage         = user32.NewProc("SendMessageW")
	postMessage         = user32.NewProc("PostMessageW")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
	setWindowPos        = user32.NewProc("SetWindowPos")

	watchers     sync.Map // номер окна -> func(hwnd uintptr), вызывается по таймеру
	watcherCount uintptr
	watcherLock  sync.Mutex
	dialogProc   = windows.NewCallback(func(hwnd, message, _, _, id uintptr) uintptr {
		const created, timer = 0, 4
		if message == created {
			// Поднимаем окно над остальными, но не держим его там постоянно
			const topmost, notTopmost, keepPlace = ^uintptr(0), ^uintptr(1), 0x13
			setWindowPos.Call(hwnd, topmost, 0, 0, 0, 0, keepPlace)
			setWindowPos.Call(hwnd, notTopmost, 0, 0, 0, 0, keepPlace)
			setForegroundWindow.Call(hwnd)
		}
		if message == created || message == timer {
			if watch, ok := watchers.Load(id); ok {
				watch.(func(uintptr))(hwnd)
			}
		}
		return 0
	})
)

func closeDialog(hwnd uintptr) {
	const wmClose = 0x10
	postMessage.Call(hwnd, wmClose, 0, 0)
}

const (
	cancellable  = 0x8
	commandLinks = 0x10
	marqueeBar   = 0x400
	timerEvents  = 0x800

	okButton     = 0x1
	cancelButton = 0x8
	closeButton  = 0x20

	firstOption = 100
)

// taskDialog возвращает номер выбранного варианта или -1, если окно закрыли
func taskDialog(heading, text string, flags, buttons uint32, options []option, watch func(hwnd uintptr)) int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var pinner runtime.Pinner
	defer pinner.Unpin()
	str := func(value string) uint64 {
		pointer, err := windows.UTF16PtrFromString(value)
		if err != nil {
			return 0
		}
		pinner.Pin(pointer)
		return uint64(uintptr(unsafe.Pointer(pointer)))
	}
	watcherLock.Lock()
	watcherCount++
	id := watcherCount
	watcherLock.Unlock()
	watchers.Store(id, watch)
	defer watchers.Delete(id)

	little := binary.LittleEndian
	links := make([]byte, 0, 12*len(options)+1)
	for index, item := range options {
		label := item.Label
		if item.Note != "" {
			label += "\n" + item.Note
		}
		links = little.AppendUint32(links, uint32(firstOption+index))
		links = little.AppendUint64(links, str(label))
	}
	// TASKDIALOGCONFIG упакована без выравнивания, поэтому собирается по смещениям
	config := make([]byte, 160)
	little.PutUint32(config[0:], 160)
	little.PutUint32(config[20:], flags|cancellable|timerEvents)
	little.PutUint32(config[24:], buttons)
	little.PutUint64(config[28:], str(title))
	little.PutUint64(config[44:], str(heading))
	little.PutUint64(config[52:], str(text))
	if len(options) > 0 {
		pinner.Pin(&links[0])
		little.PutUint32(config[60:], uint32(len(options)))
		little.PutUint64(config[64:], uint64(uintptr(unsafe.Pointer(&links[0]))))
	}
	little.PutUint64(config[140:], uint64(dialogProc))
	little.PutUint64(config[148:], uint64(id))
	pinner.Pin(&config[0])
	pressed := new(int32)
	pinner.Pin(pressed)
	result, _, _ := taskDialogIndirect.Call(uintptr(unsafe.Pointer(&config[0])), uintptr(unsafe.Pointer(pressed)), 0, 0)
	if result != 0 {
		// Без окна человек остался бы в тишине, поэтому хотя бы простое сообщение
		caption, _ := windows.UTF16PtrFromString(title)
		body, _ := windows.UTF16PtrFromString(heading + "\n\n" + text)
		_, _ = windows.MessageBox(0, body, caption, 0)
		return -1
	}
	if *pressed >= firstOption {
		return int(*pressed) - firstOption
	}
	return -1
}

func choose(ctx context.Context, heading, text string, options ...option) int {
	flags, buttons := uint32(0), uint32(okButton)
	if len(options) > 0 {
		flags, buttons = commandLinks, closeButton
	}
	return taskDialog(heading, text, flags, buttons, options, func(hwnd uintptr) {
		if ctx.Err() != nil {
			closeDialog(hwnd)
		}
	})
}

func progress(parent context.Context, heading string, work func(ctx context.Context, report func(text string, percent int)) error) error {
	const (
		user        = 0x400
		setMarquee  = user + 103
		setPosition = user + 106
		runMarquee  = user + 107
		updateText  = user + 114
	)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var lock sync.Mutex
	text, percent := " ", -1
	finished := make(chan error, 1)
	done := false
	go func() {
		err := work(ctx, func(newText string, newPercent int) {
			lock.Lock()
			defer lock.Unlock()
			text, percent = newText, newPercent
		})
		lock.Lock()
		done = true
		lock.Unlock()
		finished <- err
	}()
	shownText, shownPercent := "", -2
	taskDialog(heading, " \n ", marqueeBar, cancelButton, nil, func(hwnd uintptr) {
		lock.Lock()
		newText, newPercent, stop := text, percent, done
		lock.Unlock()
		if stop || parent.Err() != nil {
			closeDialog(hwnd)
			return
		}
		if newText != shownText {
			shownText = newText
			if pointer, err := windows.UTF16PtrFromString(newText); err == nil {
				sendMessage.Call(hwnd, updateText, 0, uintptr(unsafe.Pointer(pointer)))
			}
		}
		if newPercent != shownPercent {
			if newPercent < 0 {
				sendMessage.Call(hwnd, setMarquee, 1, 0)
				sendMessage.Call(hwnd, runMarquee, 1, 0)
			} else {
				if shownPercent < 0 {
					sendMessage.Call(hwnd, setMarquee, 0, 0)
				}
				sendMessage.Call(hwnd, setPosition, uintptr(newPercent), 0)
			}
			shownPercent = newPercent
		}
	})
	cancel() // окно закрыли крестиком или работа уже закончена
	return <-finished
}
