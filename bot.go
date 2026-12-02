package main

// Bot mode (-bot persona.md): every decrypted message from a peer goes to a local model through the OpenAI-compatible
// chat API (POST {-llm}/v1/chat/completions: Ollama, llama.cpp, LM Studio, …) with the
// persona file as the system prompt and the conversation with that peer so far; the answer goes back to the sender
// through the normal encrypted path. -to limits the bot to one peer, -first opens the conversation, -turns stops it.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

type chatTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type botEvent struct {
	peer, text string
	mine       bool // text is ours to send as is (-first), not a peer's message
}

type bot struct {
	c                   *ClientRelay
	persona, model, url string
	only                string // -to: answer only this peer ("" = anyone)
	turns, sent         int
	chats               map[string][]chatTurn
	in                  chan botEvent
	done                chan struct{}
	http                *http.Client
}

// shortcut: only the last maxContext turns per peer go to the model; summarise older ones if long chats matter.
const maxContext = 40

// loadPersona reads the persona file; lines starting with '#' are comments and are dropped.
func loadPersona(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("persona: %v", err)
	}
	var keep []string
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			keep = append(keep, l)
		}
	}
	p := strings.TrimSpace(strings.Join(keep, "\n"))
	if p == "" {
		return "", fmt.Errorf("persona %s is empty", path)
	}
	return p, nil
}

func newBot(c *ClientRelay, personaPath, model, url, only string, turns int) (*bot, error) {
	persona, err := loadPersona(personaPath)
	if err != nil {
		return nil, err
	}
	b := &bot{c: c, persona: persona, model: model, url: strings.TrimRight(url, "/"), only: only, turns: turns,
		chats: map[string][]chatTurn{}, in: make(chan botEvent, 100), done: make(chan struct{}),
		http: &http.Client{Timeout: 10 * time.Minute}}
	c.onMessage = func(from, _, text string) {
		if b.only != "" && from != b.only {
			return
		}
		select {
		case b.in <- botEvent{peer: from, text: text}:
		default:
			log.Printf("%s bot: queue full, dropped a message from %s", tag("warn"), from)
		}
	}
	go b.loop()
	return b, nil
}

// start queues the opening message to peer (it counts as a turn).
func (b *bot) start(peer, text string) { b.in <- botEvent{peer: peer, text: text, mine: true} }

// loop handles one event at a time, so the conversation stays in order and the relay handler never waits on the model.
func (b *bot) loop() {
	for ev := range b.in {
		if b.turns > 0 && b.sent >= b.turns {
			continue
		}
		reply := ev.text
		if !ev.mine {
			b.chats[ev.peer] = append(b.chats[ev.peer], chatTurn{"user", ev.text})
			var err error
			if reply, err = b.ask(b.chats[ev.peer]); err != nil {
				fmt.Printf("%s bot: %v\n", tag("warn"), err)
				continue
			}
		}
		msg, err := b.c.sealedMessage(ev.peer, reply)
		if err == nil {
			err = b.c.deliver(msg)
		}
		if err != nil {
			fmt.Printf("%s bot: not sent: %v\n", tag("warn"), err)
			continue
		}
		b.chats[ev.peer] = append(b.chats[ev.peer], chatTurn{"assistant", reply})
		b.sent++
		fmt.Printf("%s [%d] to %s: %s\n", tag("bot"), b.sent, ev.peer, reply)
		if b.turns > 0 && b.sent >= b.turns {
			fmt.Printf("%s turn limit (%d) reached\n", tag("bot"), b.turns)
			close(b.done)
		}
	}
}

// ask sends the persona and the conversation to the model server and returns the final answer text.
func (b *bot) ask(chat []chatTurn) (string, error) {
	if len(chat) > maxContext {
		chat = chat[len(chat)-maxContext:]
	}
	return chatCompletion(b.http, b.url, b.model, append([]chatTurn{{"system", b.persona}}, chat...))
}

// chatCompletion posts msgs (system turn included) to the OpenAI-compatible server and returns the final answer; bot and AI Chat share it.
func chatCompletion(client *http.Client, url, model string, msgs []chatTurn) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"model": model, "messages": msgs,
		"max_tokens": 2048, "temperature": 0.7, // gpt-oss spends part of max_tokens on its reasoning
	})
	resp, err := client.Post(url+"/v1/chat/completions", "application/json", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("model server: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out struct {
		Choices []struct {
			Message chatTurn `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || resp.StatusCode != http.StatusOK || len(out.Choices) == 0 {
		return "", fmt.Errorf("model server %s: %.200s", resp.Status, raw)
	}
	text := finalAnswer(out.Choices[0].Message.Content)
	if text == "" {
		return "", fmt.Errorf("model server: empty answer")
	}
	return text, nil
}

// finalAnswer strips gpt-oss Harmony markup, which some servers return raw: the text of the final channel, else as is.
func finalAnswer(s string) string {
	const final = "<|channel|>final<|message|>"
	if i := strings.LastIndex(s, final); i >= 0 {
		s = s[i+len(final):]
	}
	for _, tag := range []string{"<|return|>", "<|end|>"} {
		s = strings.TrimSuffix(strings.TrimSpace(s), tag)
	}
	return strings.TrimSpace(s)
}

// runBot is main() in bot mode: no prompt; returns when the turn limit is reached (Ctrl-C exits as usual).
func runBot(c *ClientRelay, personaPath, model, url, to, first string, turns int) {
	b, err := newBot(c, personaPath, model, url, to, turns)
	if err != nil {
		fmt.Printf("%s %v\n", tag("warn"), err)
		c.Disconnect()
		os.Exit(1)
	}
	fmt.Printf("Your public key: %x\n", c.publicKey)
	fmt.Printf("%s Bot mode: persona %s, model %s at %s\n", tag("bot"), personaPath, model, url)
	if to != "" {
		fmt.Printf("%s Talking only to %s\n", tag("bot"), to)
	}
	if first != "" {
		b.start(to, first)
	}
	<-b.done
	time.Sleep(2 * time.Second) // let the peer's acknowledgement of the last message arrive
	c.Disconnect()
	fmt.Println("Disconnected from relay server")
}
