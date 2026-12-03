package main

// Forward as the app does (viper-apple MessageThreading.swift:29-31,169-175, AIChatForward.swift:15-84): the text goes
// with a header line "U+2063 ⤳ Forwarded from <name>" and the body under it; a forward of a forward keeps the original
// author. From AI Chat the answer is cleaned (no reasoning block, no marker characters); several AI Chat messages go as
// one forward, each line "<who>: <text>". AI Chat itself is not a forward target (the app does not list it).

import (
	"regexp"
	"strings"
)

const (
	envMarker     = "⁣"
	forwardPrefix = "⤳ Forwarded from "
	aiAuthor      = "Viper AI"
	myForwardName = "Viper user" // the app's fallback name; this client has no display name of its own
)

// forwardEnvelope wraps body as forwarded from name; an already forwarded text keeps its original author.
func forwardEnvelope(text, name string) string {
	if from, body, ok := parseForward(text); ok {
		name, text = from, body
	}
	return envMarker + forwardPrefix + oneLine(name) + "\n" + text
}

// parseForward splits a forwarded text into its author and body.
func parseForward(text string) (from, body string, ok bool) {
	rest, ok := strings.CutPrefix(text, envMarker+forwardPrefix)
	if !ok {
		return "", text, false
	}
	from, body, _ = strings.Cut(rest, "\n")
	return from, body, true
}

// stripInvisible drops the app's envelope characters (U+2063 and the tag block): the terminal and the width
// measurement disagree on them, which shifts the panes.
func stripInvisible(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x2063 || (r >= 0xE0000 && r <= 0xE007F) {
			return -1
		}
		return r
	}, s)
}

// previewText: a message as the chat list shows it ("Forwarded: <body>" for a forward).
func previewText(text string) string {
	if _, body, ok := parseForward(text); ok {
		return "Forwarded: " + stripInvisible(body)
	}
	return stripInvisible(text)
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), envMarker, ""))
}

// sourceLine is langchain-gpt's last line «Источник: <page>» / "Source: …": the app never shows it (AIChatForward.swift:47-50).
var sourceLine = regexp.MustCompile(`(?m)^[ \t*_]*(Источник|Source)[*_]*\s*:[ \t]*.*$`)

func stripSourceLine(s string) string { return strings.TrimSpace(sourceLine.ReplaceAllString(s, "")) }

var (
	thinkBlock = regexp.MustCompile(`(?s)<think>.*?</think>`)
	thinkOpen  = regexp.MustCompile(`(?s)<think>.*$`)
)

// cleanAI is what may leave AI Chat: no reasoning block and no invisible header characters (U+2063, tag block),
// so a model's output can never pose as a reply, an edit or a card in the receiving chat.
func cleanAI(raw string) string {
	t := thinkOpen.ReplaceAllString(thinkBlock.ReplaceAllString(raw, ""), "")
	t = strings.ReplaceAll(t, "</think>", "")
	t = strings.Map(func(r rune) rune {
		if r == 0x2063 || (r >= 0xE0000 && r <= 0xE007F) {
			return -1
		}
		return r
	}, t)
	return strings.TrimSpace(t)
}

// forwardTexts: what Forward sends for msgs taken from chat src (sourceName = that chat's name).
func forwardTexts(src, sourceName string, msgs []storedMsg) []string {
	if src == aiPeer {
		var picked []storedMsg
		for _, m := range msgs {
			if cleanAI(m.Text) != "" {
				picked = append(picked, m)
			}
		}
		if len(picked) == 0 {
			return nil
		}
		who := func(m storedMsg) string {
			if m.Mine {
				return myForwardName
			}
			return aiAuthor
		}
		author, text := myForwardName, cleanAI(picked[0].Text)
		if len(picked) > 1 {
			var parts []string
			for _, m := range picked {
				parts = append(parts, who(m)+": "+cleanAI(m.Text))
			}
			text = strings.Join(parts, "\n\n")
		}
		for _, m := range picked {
			if !m.Mine {
				author = aiAuthor
			}
		}
		return []string{forwardEnvelope(text, author)}
	}
	var out []string
	for _, m := range msgs {
		name := sourceName
		if m.Mine {
			name = myForwardName
		}
		out = append(out, forwardEnvelope(m.Text, name))
	}
	return out
}
