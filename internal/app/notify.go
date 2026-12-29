package app

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	goruntime "runtime"
	"strings"
	"time"
	"unicode"

	"github.com/Maruf-Hasan1789/peerdrop/internal/discovery"
	"github.com/google/uuid"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// notifier shows system notifications.
type notifier interface {
	send(id, title, body string) error
	remove(id string)
	// raise brings the window to the front.
	raise()
}

// requestPrefix starts the ID of a notification about a file request; the
// transfer ID follows.
const requestPrefix = "request-"

// finishedDelay lets the last items of a transfer end before the user is told.
const finishedDelay = time.Second

type wailsNotifier struct{ ctx context.Context }

func (n wailsNotifier) send(id, title, body string) error {
	if goruntime.GOOS == "linux" {
		body = html.EscapeString(body) // the body may contain markup there
	}
	return runtime.SendNotification(n.ctx, runtime.NotificationOptions{ID: id, Title: title, Body: body})
}

func (n wailsNotifier) remove(id string) {
	remove := runtime.RemoveDeliveredNotification
	if goruntime.GOOS == "linux" {
		remove = runtime.RemoveNotification
	}
	if err := remove(n.ctx, id); err != nil {
		slog.Debug("cannot remove notification", "err", err)
	}
}

func (n wailsNotifier) raise() {
	runtime.WindowUnminimise(n.ctx)
	runtime.WindowShow(n.ctx)
}

// EnableNotifications asks the system for permission where that is needed.
// It waits for the user, so call it on its own goroutine, once the window is
// there. Without permission, requests bring the window to the front instead.
func (a *App) EnableNotifications(ctx context.Context) {
	if err := runtime.InitializeNotifications(ctx); err != nil {
		slog.Warn("no system notifications", "err", err)
		return
	}
	n := wailsNotifier{ctx}
	runtime.OnNotificationResponse(ctx, func(r runtime.NotificationResult) {
		// On Linux, dismissing a notification is reported as a click. That
		// must not bring up the window, except for a request.
		if r.Error == nil && (goruntime.GOOS != "linux" || strings.HasPrefix(r.Response.ID, requestPrefix)) {
			n.raise()
		}
	})
	allowed, err := runtime.RequestNotificationAuthorization(ctx)
	if err != nil || !allowed {
		slog.Info("system notifications are not allowed", "err", err)
		return
	}
	a.notifyMu.Lock()
	defer a.notifyMu.Unlock()
	a.notifier = n
}

// SetWindowFocused is how the frontend says whether the user is looking at
// the window. Notifications are only sent when they are not.
func (a *App) SetWindowFocused(focused bool) {
	a.notifyMu.Lock()
	defer a.notifyMu.Unlock()
	a.unfocused = !focused
}

// activeNotifier returns nil if the user should not be notified.
func (a *App) activeNotifier() notifier {
	a.notifyMu.Lock()
	defer a.notifyMu.Unlock()
	if !a.unfocused {
		return nil
	}
	return a.notifier
}

// notify sends a notification if the window is not in use, without waiting
// for the system. It reports false if there will be none.
func (a *App) notify(id, title, body string) bool {
	n := a.activeNotifier()
	if n == nil {
		return false
	}
	title, body = notificationText(title, 80), notificationText(body, 200)
	go func() {
		if err := n.send(id, title, body); err != nil {
			slog.Warn("cannot send notification", "err", err)
			if strings.HasPrefix(id, requestPrefix) {
				n.raise() // somebody waits for an answer
			}
		}
	}()
	return true
}

func (a *App) notifyRequest(transferId string, peer discovery.Peer, names []string) bool {
	body := itemCount(len(names))
	if len(names) == 1 {
		body = names[0]
	}
	return a.notify(requestPrefix+transferId, displayName(peer)+" wants to send you files", body)
}

// requestAnswered removes the notification about a request.
func (a *App) requestAnswered(transferId string) {
	a.notifyMu.Lock()
	n := a.notifier
	a.notifyMu.Unlock()
	if n != nil {
		go n.remove(requestPrefix + transferId)
	}
}

// outcome is how one item ended. An empty reason means that it worked.
type outcome struct {
	name    string
	peer    string
	sending bool
	reason  string
}

// itemFinished collects what ended, so that a transfer with many items gives
// one notification, once nothing is running any more. o is nil if there is
// nothing to say, because the user cancelled the item.
func (a *App) itemFinished(o *outcome) {
	a.notifyMu.Lock()
	defer a.notifyMu.Unlock()
	if o != nil {
		a.outcomes = append(a.outcomes, *o)
	}
	if a.outcomesTimer != nil {
		a.outcomesTimer.Stop()
	}
	a.outcomesTimer = time.AfterFunc(finishedDelay, a.notifyFinished)
}

func (a *App) itemFailed(o outcome, cancelled string) {
	if cancelled == "here" {
		a.itemFinished(nil)
		return
	}
	a.itemFinished(&o)
}

func (a *App) notifyFinished() {
	a.sessionsMu.Lock()
	running := len(a.active)
	a.sessionsMu.Unlock()
	if running > 0 {
		return // the next item to end comes back here
	}
	a.notifyMu.Lock()
	outcomes := a.outcomes
	a.outcomes = nil
	a.notifyMu.Unlock()
	if len(outcomes) > 0 {
		title, body := summarize(outcomes)
		a.notify(uuid.NewString(), title, body)
	}
}

func summarize(outcomes []outcome) (title, body string) {
	var sent, received, failed int
	first := outcomes[0]
	alike := true // same device, direction and success
	for _, o := range outcomes {
		switch {
		case o.reason != "":
			failed++
		case o.sending:
			sent++
		default:
			received++
		}
		alike = alike && o.peer == first.peer && o.sending == first.sending && (o.reason == "") == (first.reason == "")
	}

	if alike {
		switch {
		case first.reason == "" && first.sending:
			title = "Sent to " + first.peer
		case first.reason == "":
			title = "Received from " + first.peer
		case first.sending:
			title = "Couldn't send to " + first.peer
		default:
			title = "Couldn't receive from " + first.peer
		}
		if len(outcomes) > 1 {
			return title, itemCount(len(outcomes))
		}
		if first.reason != "" {
			return title, first.name + ": " + first.reason
		}
		return title, first.name
	}

	title = "Transfers finished"
	if failed > 0 {
		title = "Some transfers failed"
	}
	var parts []string
	for _, p := range []struct {
		n    int
		what string
	}{{received, "received"}, {sent, "sent"}, {failed, "failed"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	return title, strings.Join(parts, " · ")
}

func itemCount(n int) string {
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n)
}

// notificationText makes text safe to show. Names in it are chosen by other
// devices, and systems treat some characters specially: Windows builds XML
// from it, and Linux allows markup. Invisible characters could disguise a
// name, except for the one that joins emoji.
func notificationText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '<' || r == '[':
			return '('
		case r == '>' || r == ']':
			return ')'
		case unicode.IsSpace(r) || unicode.IsControl(r):
			return ' '
		case r != '\u200d' && unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if runes := []rune(s); len(runes) > max {
		s = string(runes[:max-1]) + "…"
	}
	return s
}
