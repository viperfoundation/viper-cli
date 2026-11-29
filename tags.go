package main

import "os"

// Output type tags instead of emoji: "[ok]", "[warn]", … colored only on a terminal with NO_COLOR unset.
var useColor = os.Getenv("NO_COLOR") == "" && isTerminal(os.Stdout)

var tagColors = map[string]string{
	"ok": "32", "error": "31", "warn": "33", "info": "36", "msg": "1;35",
	"sent": "34", "crypto": "2;34", "net": "90", "bot": "95", "online": "1;32", "offline": "90",
}

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// tag returns "[name]", in the type's ANSI color when useColor is set.
func tag(name string) string {
	if useColor {
		return "\x1b[" + tagColors[name] + "m[" + name + "]\x1b[0m"
	}
	return "[" + name + "]"
}
