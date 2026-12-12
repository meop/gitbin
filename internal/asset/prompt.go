package asset

import (
	"fmt"
	"strings"

	"github.com/meop/golie/ui"
)

// Unattended says nobody is there to answer a prompt: no terminal, or --non-interactive. --yes only answers
// confirmations. While it is true a prompt takes its automatic answer where there is no choice, and otherwise fails.
var Unattended = func() bool { return !ui.Interactive() }

func noChoice(label, what string, candidates []string) error {
	return fmt.Errorf("%s: %s to choose and nobody to ask (candidates: %s)", label, what, strings.Join(candidates, ", "))
}

// Empty input selects item 1; 0 or invalid input returns ErrSkip.
func readSingle() (int, error) {
	return ui.ReadSingle("enter number")
}

func readMultiFirstWithShowMore(promptN, parseN int) ([]int, error) {
	line := ui.ReadLine(fmt.Sprintf("enter number(s) [empty=1] (0=skip | 1[,][-]%d): ", promptN))
	if line == "" {
		return []int{1}, nil
	}
	indices, err := parseMultiSelect(line, parseN)
	if err != nil || indices == nil {
		return nil, ErrSkip
	}
	return indices, nil
}

// Empty input selects the preferredN items, never "show more"; 0 or invalid input returns ErrSkip.
func readMultiAllShowMore(preferredN, maxN int) ([]int, error) {
	line := ui.ReadLine(fmt.Sprintf("enter number(s) [empty=all] (0=skip | 1[,][-]%d): ", maxN))
	if line == "" {
		all := make([]int, preferredN)
		for i := range all {
			all[i] = i + 1
		}
		return all, nil
	}
	indices, err := parseMultiSelect(line, maxN)
	if err != nil || indices == nil {
		return nil, ErrSkip
	}
	return indices, nil
}

// Empty input selects all items; 0 or invalid input returns ErrSkip.
func readMultiAll(n int) ([]int, error) {
	line := ui.ReadLine(fmt.Sprintf("enter number(s) [empty=all] (0=skip | 1[,][-]%d): ", n))
	indices, err := parseMultiSelect(line, n)
	if err != nil || indices == nil {
		return nil, ErrSkip
	}
	return indices, nil
}

// Empty input selects item 1; 0 or invalid input returns ErrSkip.
func readMultiFirst(n int) ([]int, error) {
	line := ui.ReadLine(fmt.Sprintf("enter number(s) [empty=1] (0=skip | 1[,][-]%d): ", n))
	if line == "" {
		return []int{1}, nil
	}
	indices, err := parseMultiSelect(line, n)
	if err != nil || indices == nil {
		return nil, ErrSkip
	}
	return indices, nil
}

// Empty or invalid input selects nothing and proceeds; 0 returns ErrSkip.
func readMultiOptional(action string, n int) ([]int, error) {
	line := ui.ReadLine(fmt.Sprintf("enter number(s) %s [empty=skip] (0=skip | 1[,][-]%d): ", action, n))
	if line == "" {
		return nil, nil
	}
	indices, err := parseMultiSelect(line, n)
	if err != nil {
		return nil, ErrSkip
	}
	if indices == nil {
		return nil, ErrSkip
	}
	return indices, nil
}
