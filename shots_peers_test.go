//go:build shots

package main

// The signal -> buy case filmed from two REAL Bot tabs on TON TESTNET: peer A (VIPER_BOT_PEER=a, Viper's signal service) and
// peer B (=b, a user's bot). Every key press runs the real viper-bot command; nothing is replayed. Writes, into $PEER_FILM:
// NN-a.ansi, NN-b.ansi (both screens after each step) and steps.json ({cmd, out, rc, note, a, b, active, key} per step).
//
//	PEER_FILM=/dir VIPER_BOT_DIR=~/Desktop/viper-quant go test -tags shots -run TestPeerFilm -timeout 20m .

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func TestPeerFilm(t *testing.T) {
	out := os.Getenv("PEER_FILM")
	if out == "" {
		t.Skip("PEER_FILM not set")
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	open := func(role string) tuiModel {
		t.Setenv("VIPER_BOT_PEER", role)
		m := testTUI(t)
		m.w, m.h, m.relay = 104, 31, "online"
		return feed(m, m.openBot()().(botLoadedMsg))
	}
	m := map[string]tuiModel{"a": open("a"), "b": open("b")}
	type step struct {
		Cmd    string `json:"cmd"`
		Out    string `json:"out"`
		RC     int    `json:"rc"`
		Note   string `json:"note"`
		A      string `json:"a"`
		B      string `json:"b"`
		Active string `json:"active"`
		Key    string `json:"key"`
	}
	var steps []step
	refresh := func(r string) {
		x := m[r]
		c := x.refreshBot()
		m[r] = feed(x, c().(botLoadedMsg))
	}
	shot := func(active, key, note, cmd, res string, rc int) {
		n := len(steps) + 1
		s := step{cmd, res, rc, note, fmt.Sprintf("%02d-a.ansi", n), fmt.Sprintf("%02d-b.ansi", n), active, key}
		for r, f := range map[string]string{"a": s.A, "b": s.B} {
			if err := os.WriteFile(filepath.Join(out, f), []byte(m[r].View()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		steps = append(steps, s)
		j, _ := json.MarshalIndent(steps, "", " ")
		os.WriteFile(filepath.Join(out, "steps.json"), j, 0o644)
	}
	// run: the answer of the command a key press started, fed back to the tab like the TUI does, then the tab refreshed.
	run := func(r string, cmd tea.Cmd) (string, int) {
		var res string
		rc := 0
		for _, c := range cmd().(tea.BatchMsg) {
			if d, ok := c().(botDoneMsg); ok {
				res = strings.TrimSpace(d.out)
				if d.err != nil {
					rc = 1
				}
				m[r] = feed(m[r], d)
				refresh(r)
			}
		}
		return res, rc
	}
	press1 := func(r string, k rune) tea.Cmd {
		x, c := press(m[r], runeKey(k))
		m[r] = x
		return c
	}
	confirmed := func(r string, k rune, ask, running, done string) {
		press1(r, k)
		if m[r].bot.confirm == nil {
			t.Fatalf("%s: %c asked nothing: %s", r, k, m[r].bot.msg)
		}
		args := strings.Join(m[r].bot.confirm.args, " ")
		shot(r, string(k), ask, "", "", 0)
		c := press1(r, 'y')
		shot(r, "y", running, "", "", 0)
		res, rc := run(r, c)
		shot(r, "", done, "./viper-bot "+args, res, rc)
		if rc != 0 {
			t.Fatalf("%s: %s", args, res)
		}
	}
	chain := func() { time.Sleep(25 * time.Second) } // the receiver's transaction lands a few blocks after the sender's

	shot("", "", "Слева пир A — сервис сигналов Viper, справа пир B — бот пользователя. Оба кошелька в тестнете TON: монеты без ценности.", "", "", 0)
	confirmed("a", 's', "A: отправить пиру B тестовый сигнал на покупку BTC. Это TEST-сигнал, не от правила: все четыре правила сейчас в шорте.",
		"A подписывает и отправляет сигнал on-chain: перевод 0,005 тестового TON с комментарием viper-signal/1 и меткой.",
		"Сигнал ушёл: в комментарии правило, монета, сторона, размер, статистика и метка «paper/demo — not investment advice — no proven edge (0/130)».")
	chain()
	c := press1("b", 'g')
	shot("b", "g", "B: бот читает входящие. Доверяет только сообщениям с адреса A и применяет лимиты пользователя.", "", "", 0)
	res, rc := run("b", c)
	shot("b", "", "Сигнал пришёл в Bot tab пира B: TEST, $"+botTestSignalUSD+" BTC, статистика и метка. Ручное подтверждение включено — бот ждёт пользователя.",
		"./viper-bot ton follow", res, rc)
	confirmed("b", 'b', "Пользователь жмёт b: купить через A. Бот спрашивает y — без подтверждения ничего не платится.",
		"B платит A тестовыми TON с номером заказа: сумма = $ / цена TON из трекера + комиссия A 1 %.",
		"Заказ оплачен on-chain. Теперь очередь A.")
	chain()
	confirmed("a", 'x', "A: исполнить оплаченные заказы. В тестнете нет DEX с BTC, поэтому A — ДЕМО-маркетмейкер по отслеживаемой цене.",
		"A записывает исполнение, оставляет комиссию и шлёт B квитанцию viper-fill/1.",
		"Заказ исполнен: бумажный BTC по цене трекера, комиссия A в тестовых TON, квитанция ушла B.")
	chain()
	c = press1("b", 'g')
	res, rc = run("b", c)
	shot("b", "", "B получает квитанцию A: заказ помечен исполненным, в квитанции количество, цена и комиссия.", "./viper-bot ton follow", res, rc)
	refresh("a")
	refresh("b")
	shot("", "", "Итог на обеих сторонах: балансы в тестнете, сигнал, заказ, исполнение, комиссия. Только бумага/демо, не инвестиционный совет.", "", "", 0)
}
