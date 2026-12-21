package main

import (
	"context"
	"os/exec"
	"regexp"
	"testing"
	"time"
)

// `matchd -bot-noise N` 要一路传到坐进席位的 bot：matchd 拉起 roomd 时带 `-bot-noise N`，roomd
// 拉起 bot-seat 时带 `--noise N`。bot 的 welcome 那一行经 roomd、matchd 两层转播回到 matchd 的
// 日志里，那里写着 `noise=N` —— 这一条验的就是那一行。
func TestBotNoiseReachesTheBotMatchdStarts(t *testing.T) {
	e := newDrainEnv(t, "-bot-noise", "16", "-ticks", "6000")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, e.bin["roomcli"], "-match", e.match, "-account", "21", "-expect", "", "-idle").CombinedOutput()
	if err != nil {
		t.Fatalf("roomcli: %v\n%s\n--- matchd:\n%s", err, out, e.c.log("matchd"))
	}
	log := e.c.log("matchd")
	if !regexp.MustCompile(`(?m)^.*bot +1 +\| bot +welcome .*noise=16\s*$`).MatchString(log) {
		t.Fatalf("the bot in seat 1 was not started with --noise 16:\n%s", log)
	}
}
