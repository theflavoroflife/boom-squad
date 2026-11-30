package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Steam 平台（OVERVIEW §20.2：L1a 在 Steam 下"这一整块被 Steamworks 替掉"）。
//
// 客户端从 Steam 客户端拿一张会话票（`ISteamUser::GetAuthTicketForWebApi`，带着
// `steamIdentity` 这个身份串），十六进制交给 `/v1/signin?platform=steam&ticket=…`。
// gated 拿它去问 Steam 的 Web API（`ISteamUserAuth/AuthenticateUserTicket`），
// 拿回来的 SteamID 就是 `player_auth` 的外部 ID —— 之后走和 `dev` 平台完全同一个
// `Store.SignIn`。链上别的东西一行不用改。
//
// **这条路径今天只在一个假的 Steam API 上测过**（`steam_test.go`）：真测要 App ID
// 和 Web API key（发行商密钥，`partner.steam-api.com`）。

// steamIdentity 是客户端调 `GetAuthTicketForWebApi` 时传的身份串。两边必须一致，
// Steam 拿它防止一张为别的服务签发的票被拿来这里用。
const steamIdentity = "boom-squad-gated"

// steamConfig 是 Steam 平台的配置。零值 = 这个平台没开。
type steamConfig struct {
	api   string // Web API 的根，默认 https://partner.steam-api.com（测试里换成假的）
	key   string // 发行商 Web API key（从文件读，不进 argv）
	appID string
	http  *http.Client
}

func (c steamConfig) enabled() bool { return c.key != "" && c.appID != "" }

func loadSteamConfig(api, keyFile, appID string) (steamConfig, error) {
	if keyFile == "" && appID == "" {
		return steamConfig{}, nil
	}
	if keyFile == "" || appID == "" {
		return steamConfig{}, errors.New("the steam platform needs both -steam-key and -steam-appid")
	}
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return steamConfig{}, err
	}
	key := strings.TrimSpace(string(raw))
	if key == "" {
		return steamConfig{}, fmt.Errorf("%s is empty", keyFile)
	}
	return steamConfig{api: strings.TrimRight(api, "/"), key: key, appID: appID,
		http: &http.Client{Timeout: 10 * time.Second}}, nil
}

// errSteamRefused 是 Steam 说"这张票不行"（过期、伪造、不是这个 App 的）。
// 和"Steam 连不上"分开：前者是 401（让玩家重新拿票），后者是 502（我们这边的事）。
var errSteamRefused = errors.New("steam refused the ticket")

// errSteamBanned 是票是真的，但这个账号被发行商或者 VAC 封了。
var errSteamBanned = errors.New("this steam account is banned")

// authenticate 问 Steam 这张票是谁的，返回 SteamID（十进制字符串）。
func (c steamConfig) authenticate(ctx context.Context, ticketHex string) (string, error) {
	if _, err := hex.DecodeString(ticketHex); err != nil || ticketHex == "" {
		return "", fmt.Errorf("%w: the ticket is not hex", errSteamRefused)
	}
	q := url.Values{}
	q.Set("key", c.key)
	q.Set("appid", c.appID)
	q.Set("ticket", ticketHex)
	q.Set("identity", steamIdentity)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.api+"/ISteamUserAuth/AuthenticateUserTicket/v1/?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// **不把 err 原样往外传**：它带着 URL，而 URL 里有 key。
		return "", errors.New("steam web api unreachable")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("steam web api answered %s", resp.Status)
	}
	var out struct {
		Response struct {
			Params *struct {
				Result          string `json:"result"`
				SteamID         string `json:"steamid"`
				OwnerSteamID    string `json:"ownersteamid"`
				VACBanned       bool   `json:"vacbanned"`
				PublisherBanned bool   `json:"publisherbanned"`
			} `json:"params"`
			Error *struct {
				Code int    `json:"errorcode"`
				Desc string `json:"errordesc"`
			} `json:"error"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", errors.New("steam web api answered something that is not its JSON")
	}
	r := out.Response
	if r.Error != nil {
		return "", fmt.Errorf("%w: %d %s", errSteamRefused, r.Error.Code, r.Error.Desc)
	}
	if r.Params == nil || r.Params.Result != "OK" || r.Params.SteamID == "" {
		return "", fmt.Errorf("%w: no OK result", errSteamRefused)
	}
	if r.Params.VACBanned || r.Params.PublisherBanned {
		return "", errSteamBanned
	}
	// 家庭共享：借来的游戏，票上的人和拥有者不是同一个。账号跟的是**玩的那个人**
	// （steamid），不是拥有者 —— 否则一家人共用一个号。
	return r.Params.SteamID, nil
}
