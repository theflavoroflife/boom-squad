package wire

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
)

// 票据钥匙的文件格式：**一行十六进制**，结尾的换行可有可无。
//
// 不用 PEM：PEM 要一个 ASN.1 解析器把 32 个字节包起来再拆开，而这里只有
// 两个程序（gate 写、roomd 读）在交换它。十六进制能被人看、能被
// `cat` 出来贴进一个配置里，而且长度错一位就是一次报错。
//
//	<prefix>      私钥种子，32 字节 → 64 个十六进制字符。0600。只有 gate 读它
//	<prefix>.pub  公钥，32 字节 → 64 个十六进制字符。roomd 读它
//
// 私钥文件存的是**种子**而不是 Go 的 64 字节 `PrivateKey`（种子 ‖ 公钥）：
// 后者多存的那一半是冗余，而冗余的两半对不上的那天，签出来的票验不过，
// 症状是"票据坏了"而不是"钥匙文件坏了"。

// GenerateTicketKey 生成一对钥匙，写到 `<prefix>` 和 `<prefix>.pub`。
// 两个文件都已存在时拒绝覆盖 —— 换钥匙 = 作废每一张已经签出去的票。
func GenerateTicketKey(prefix string) (ed25519.PublicKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := writeNew(prefix, hex.EncodeToString(priv.Seed())+"\n", 0o600); err != nil {
		return nil, err
	}
	if err := writeNew(prefix+".pub", hex.EncodeToString(pub)+"\n", 0o644); err != nil {
		return nil, err
	}
	return pub, nil
}

// LoadTicketPrivateKey 读 gate 的私钥（种子）。
func LoadTicketPrivateKey(path string) (ed25519.PrivateKey, error) {
	seed, err := readHex(path, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// LoadTicketPublicKey 读房间验票用的公钥。
func LoadTicketPublicKey(path string) (ed25519.PublicKey, error) {
	b, err := readHex(path, ed25519.PublicKeySize)
	if err != nil {
		return nil, err
	}
	return ed25519.PublicKey(b), nil
}

func readHex(path string, want int) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, fmt.Errorf("%s: not a hex key: %v", path, err)
	}
	if len(b) != want {
		return nil, fmt.Errorf("%s: %d bytes, want %d", path, len(b), want)
	}
	return b, nil
}

func writeNew(path, body string, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(body); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
