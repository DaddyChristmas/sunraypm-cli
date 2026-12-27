// Part of the sunRayPM CLI. Licensed under the MIT License, see LICENSE.
package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// ANSI color codes. They are empty when the output does not go to a terminal.
var (
	colorReset  = "\033[0m"
	colorBold   = "\033[1m"
	colorGold   = "\033[38;5;214m"
	colorCyan   = "\033[36m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorRed    = "\033[31m"
	colorGray   = "\033[90m"
)

// setUpColors leaves the codes out of files and pipes, and where NO_COLOR asks for it.
func setUpColors() {
	if term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "" {
		return
	}
	for _, color := range []*string{&colorReset, &colorBold, &colorGold, &colorCyan, &colorGreen, &colorYellow, &colorRed, &colorGray} {
		*color = ""
	}
	for state := range stateColors {
		stateColors[state] = ""
	}
}

// exitCode is what a single command ends with, so that scripts notice when it failed.
var exitCode int

func fail(format string, args ...any) {
	exitCode = 1
	fmt.Fprintf(os.Stderr, "%sError:%s %s\n", colorRed, colorReset, fmt.Sprintf(format, args...))
}

func usage(text string) {
	exitCode = 2
	fmt.Fprintln(os.Stderr, "Usage: "+text)
}

func done(format string, args ...any) {
	fmt.Printf("%s[OK]%s %s\n", colorGreen, colorReset, fmt.Sprintf(format, args...))
}

func heading(title, detail string) {
	fmt.Printf("\n%s%s%s", colorGold+colorBold, title, colorReset)
	if detail != "" {
		fmt.Printf("  %s%s%s", colorGray, detail, colorReset)
	}
	fmt.Print("\n\n")
}

func paint(color, text string) string { return color + text + colorReset }

func printJSON(value any) {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		fail("%v", err)
	}
}

var colorCodes = regexp.MustCompile("\033\\[[0-9;]*m")

// textWidth is the number of characters that are seen.
func textWidth(text string) int { return utf8.RuneCountInString(colorCodes.ReplaceAllString(text, "")) }

func padRight(text string, width int) string {
	return text + strings.Repeat(" ", max(0, width-textWidth(text)))
}

// shorten cuts a text to a number of characters (not bytes, which would break umlauts).
func shorten(text string, width int) string {
	if runes := []rune(text); len(runes) > width {
		return string(runes[:max(0, width-1)]) + "…"
	}
	return text
}

func shortID(id string) string { return id[:min(8, len(id))] }

// table prints rows in columns and ignores color codes when it lines them up.
type table struct {
	header []string
	rows   [][]string
}

func newTable(header ...string) *table { return &table{header: header} }

func (t *table) add(cells ...string) { t.rows = append(t.rows, cells) }

func (t *table) write(w io.Writer) {
	widths := make([]int, len(t.header))
	for _, row := range append([][]string{t.header}, t.rows...) {
		for i, cell := range row {
			widths[i] = max(widths[i], textWidth(cell))
		}
	}
	line := func(cells []string, color string) {
		var out strings.Builder
		for i, cell := range cells {
			if i == len(cells)-1 {
				out.WriteString(cell)
			} else {
				out.WriteString(padRight(cell, widths[i]+2))
			}
		}
		fmt.Fprintln(w, "  "+color+out.String()+colorReset)
	}
	line(t.header, colorBold)
	for _, row := range t.rows {
		line(row, "")
	}
}

func (t *table) print() { t.write(os.Stdout) }

func progressBar(percent float64) string {
	filled := int(min(100, max(0, percent)) / 10)
	return colorGreen + strings.Repeat("█", filled) + colorGray + strings.Repeat("░", 10-filled) + colorReset
}

// ─── MONEY ──────────────────────────────────────────────────────────────────

const defaultCurrency = "EUR"

var currencySymbols = map[string]string{"EUR": "€", "USD": "$", "GBP": "£", "JPY": "¥"}

var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

func readCurrency(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if !currencyPattern.MatchString(code) {
		return defaultCurrency
	}
	return code
}

// formatMoney shows an amount without decimals: "€1,250", "-€300", "CHF 1,250".
func formatMoney(amount float64, currency string) string {
	digits := fmt.Sprintf("%.0f", math.Abs(math.Round(amount)))
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	code := readCurrency(currency)
	symbol, ok := currencySymbols[code]
	if !ok {
		symbol = code + " "
	}
	if math.Round(amount) < 0 {
		return "-" + symbol + digits
	}
	return symbol + digits
}

// formatDifference is formatMoney with a plus for amounts above zero.
func formatDifference(amount float64, currency string) string {
	if math.Round(amount) > 0 {
		return "+" + formatMoney(amount, currency)
	}
	return formatMoney(amount, currency)
}

// currenciesOf lists the currencies of the tasks that carry costs, the most used one first.
func currenciesOf(tasks []Task) []string {
	uses := map[string]int{}
	var codes []string
	for _, task := range costTasks(tasks) {
		if task.plannedCost() <= 0 && task.actualCost() <= 0 {
			continue
		}
		code := readCurrency(task.Currency)
		if uses[code]++; uses[code] == 1 {
			codes = append(codes, code)
		}
	}
	slices.SortStableFunc(codes, func(a, b string) int { return cmp.Compare(uses[b], uses[a]) })
	return codes
}

// mainCurrency is the one to show totals in.
func mainCurrency(tasks []Task) string {
	return firstNonEmpty(append(currenciesOf(tasks), defaultCurrency)...)
}

func firstNonEmpty(values ...string) string { return cmp.Or(values...) }
