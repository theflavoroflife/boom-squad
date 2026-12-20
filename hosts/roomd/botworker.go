package main

import (
	"fmt"
	"strconv"
	"strings"
)

// botworker 本身（拉起 `bot-seat`、收场、转日志）在 `hosts/internal/roomutil`，
// `roomd` 和 `battled` 共用一份。这里只剩 `-bot` 这个参数怎么解析。

// botTickets 是 `-bot SEAT=FILE` 那个可重复的参数。
type botTickets map[int]string

func (b botTickets) String() string {
	var parts []string
	for s, f := range b {
		parts = append(parts, fmt.Sprintf("%d=%s", s, f))
	}
	return strings.Join(parts, ",")
}

func (b botTickets) Set(v string) error {
	seat, file, ok := strings.Cut(v, "=")
	if !ok || file == "" {
		return fmt.Errorf("want SEAT=TICKETFILE, got %q", v)
	}
	s, err := strconv.Atoi(seat)
	if err != nil || s < 0 {
		return fmt.Errorf("%q is not a seat", seat)
	}
	if _, dup := b[s]; dup {
		return fmt.Errorf("seat %d has two bot tickets", s)
	}
	b[s] = file
	return nil
}
