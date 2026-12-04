package tui

import (
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/muesli/termenv"
)

func hexLuminance(t *testing.T, hex string) float64 {
	t.Helper()
	var c [3]float64
	for i := range c {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatalf("bad colour %q: %v", hex, err)
		}
		f := float64(v) / 255
		if f <= 0.03928 {
			c[i] = f / 12.92
		} else {
			c[i] = math.Pow((f+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*c[0] + 0.7152*c[1] + 0.0722*c[2]
}

func contrastRatio(t *testing.T, a, b string) float64 {
	la, lb := hexLuminance(t, a), hexLuminance(t, b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func TestChromeContrastFromStyleTable(t *testing.T) {
	data, err := os.ReadFile("testdata/v6/style.md")
	if err != nil {
		t.Fatal(err)
	}
	hexRe := regexp.MustCompile("^`(#[0-9a-fA-F]{6})`$")
	dark, light := map[string]string{}, map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 {
			continue
		}
		role := strings.TrimSpace(cells[1])
		d := hexRe.FindStringSubmatch(strings.TrimSpace(cells[2]))
		l := hexRe.FindStringSubmatch(strings.TrimSpace(cells[3]))
		if d == nil || l == nil {
			continue
		}
		dark[role], light[role] = d[1], l[1]
	}
	if dark["chrome"] != chrome.Dark || light["chrome"] != chrome.Light {
		t.Fatalf("chrome constants %q/%q differ from table %q/%q", chrome.Dark, chrome.Light, dark["chrome"], light["chrome"])
	}
	for _, role := range []string{"text", "dim", "warn", "block", "accent", "approve", "override"} {
		for name, col := range map[string]map[string]string{"dark": dark, "light": light} {
			fg, ok := col[role]
			if !ok {
				t.Fatalf("role %s missing from table", role)
			}
			bg := chrome.Dark
			if name == "light" {
				bg = chrome.Light
			}
			if r := contrastRatio(t, fg, bg); r < 4.5 {
				t.Errorf("%s %s on chrome: contrast %.2f < 4.5", role, name, r)
			}
		}
	}
}

func TestBandOn(t *testing.T) {
	orig := colorProfile
	defer func() { colorProfile = orig }()
	tests := []struct {
		name    string
		profile termenv.Profile
		color   bool
		w, h    int
		want    bool
	}{
		{"true colour 80x24", termenv.TrueColor, true, 80, 24, true},
		{"256 colours 80x24", termenv.ANSI256, true, 80, 24, true},
		{"16 colours 80x24", termenv.ANSI, true, 80, 24, false},
		{"ascii 80x24", termenv.Ascii, true, 80, 24, false},
		{"true colour 79x24", termenv.TrueColor, true, 79, 24, false},
		{"true colour 80x23", termenv.TrueColor, true, 80, 23, false},
		{"colour off", termenv.TrueColor, false, 80, 24, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			colorProfile = func() termenv.Profile { return tc.profile }
			a := &App{width: tc.w, height: tc.h}
			a.terminalCapabilities.Color = tc.color
			if got := a.bandOn(); got != tc.want {
				t.Fatalf("bandOn() = %v, want %v", got, tc.want)
			}
		})
	}
}
