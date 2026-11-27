package web

import (
	"io/fs"
	"strconv"
	"strings"
)

// formatCents 120050 -> "¥1,200.50"。
func formatCents(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	whole := cents / 100
	frac := cents % 100
	grouped := groupDigits(whole)
	return sign + "¥" + grouped + "." + pad2(frac)
}

func groupDigits(n int64) string {
	raw := strconv.FormatInt(n, 10)
	if len(raw) <= 3 {
		return raw
	}
	var parts []string
	for len(raw) > 3 {
		parts = append([]string{raw[len(raw)-3:]}, parts...)
		raw = raw[:len(raw)-3]
	}
	parts = append([]string{raw}, parts...)
	return strings.Join(parts, ",")
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

// centsToYuan 120050 -> "1200.50"（后台金额输入框）。
func centsToYuan(cents int64) string {
	return strconv.FormatFloat(float64(cents)/100, 'f', 2, 64)
}

// formatQty 500 -> "500"，2.5 -> "2.5"。
func formatQty(qty float64) string {
	if qty == float64(int64(qty)) {
		return strconv.FormatInt(int64(qty), 10)
	}
	return strconv.FormatFloat(qty, 'f', -1, 64)
}

func fsSub(root fs.FS, dir string) (fs.FS, error) { return fs.Sub(root, dir) }
