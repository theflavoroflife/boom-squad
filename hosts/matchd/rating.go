package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ratingFrom 让撮合器在有人排队时问 apid 这个人的等级分：`GET /v1/profile`，带他自己的会话 ——
// 和 C# 客户端问战绩走的是同一条路（apid 拿会话去 gated 问是谁，再问经济库）。apid 不答、答的不是
// 200、答的不是 `mmr N` 开头，都是错；`Enqueue` 把错当成"不知道"。
func ratingFrom(api string) RatingFunc {
	client := &http.Client{Timeout: 5 * time.Second}
	return func(account uint64, session []byte) (int, error) {
		if session == nil {
			return 0, errors.New("no session to ask apid with")
		}
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, api+"/v1/profile", nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Session "+hex.EncodeToString(session))
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode != http.StatusOK {
			return 0, fmt.Errorf("apid answered %d to /v1/profile: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		first, _, _ := strings.Cut(string(body), "\n")
		fields := strings.Fields(first)
		if len(fields) != 2 || fields[0] != "mmr" {
			return 0, fmt.Errorf("apid's profile does not start with `mmr N`: %q", first)
		}
		mmr, err := strconv.Atoi(fields[1])
		if err != nil || mmr < 0 {
			return 0, fmt.Errorf("apid's rating is not a non-negative integer: %q", fields[1])
		}
		return mmr, nil
	}
}
