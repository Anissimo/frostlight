//go:build !windows

package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"fyne.io/systray"
	"github.com/ncruces/zenity"
)

func setIcon() { systray.SetIcon(pngBytes(snowflake())) }

func hideWindow(*exec.Cmd) {}

func choose(ctx context.Context, heading, text string, options ...option) int {
	common := []zenity.Option{zenity.Context(ctx), zenity.Title(title), zenity.NoIcon}
	switch len(options) {
	case 0:
		_ = zenity.Info(heading+"\n\n"+text, append(common, zenity.OKLabel("Понятно"))...)
		return -1
	case 1, 2:
		common = append(common, zenity.OKLabel(options[0].Label), zenity.CancelLabel("Закрыть"))
		if len(options) == 2 {
			common = append(common, zenity.ExtraButton(options[1].Label))
		}
		switch err := zenity.Question(heading+"\n\n"+text, common...); {
		case err == nil:
			return 0
		case errors.Is(err, zenity.ErrExtraButton):
			return 1
		}
		return -1
	}
	var labels []string
	for _, item := range options {
		labels = append(labels, strings.TrimSuffix(item.Label+" - "+item.Note, " - "))
	}
	choice, err := zenity.List(heading+"\n"+text, labels, append(common, zenity.DisallowEmpty())...)
	if err != nil {
		return -1
	}
	for index, label := range labels {
		if label == choice {
			return index
		}
	}
	return -1
}

func progress(parent context.Context, heading string, work func(ctx context.Context, report func(text string, percent int)) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	dialog, err := zenity.Progress(zenity.Context(parent), zenity.Title(heading), zenity.NoIcon)
	if err != nil {
		return err
	}
	defer dialog.Close()
	go func() {
		select {
		case <-dialog.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	return work(ctx, func(text string, percent int) {
		_ = dialog.Text(text)
		_ = dialog.Value(max(percent, 0))
	})
}
