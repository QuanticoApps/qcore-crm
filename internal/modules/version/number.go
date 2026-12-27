package version

import (
	_ "embed"
	"strconv"
	"strings"
)

// versions has a line for each version, newest first: its number and what it
// changed. It is built in, so the number is known where git is not, as on Railway.
//
//go:embed versions.txt
var versions string

// number is the version this program is: the number people are told and quote.
var number = newestOf(versions)

func newestOf(list string) int {
	first, _, _ := strings.Cut(list, " ")
	n, _ := strconv.Atoi(first) // the tests hold the file to its form
	return n
}
