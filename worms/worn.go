package worms

import (
	"encoding/binary"
	"fmt"
	"strings"

	"gitlab.papegames.com/xingyin/boom-squad/worms/simhost"
)

// 「戴着什么」那一块：容器版本 3 的末尾，每个席位开局那刻戴着的装饰物 id
// （`sim::replay::WornBlock` 在这里的手抄，判据逐条一样）。
//
// 布局全是单字节长度 + UTF-8 字节：
//
//	u8 席位数 | 每席：u8 件数 | 每件：u8 长度 | 长度个字节
//
// 它**自描述**：从头读到尾必须刚好读完。头部预留区的前两个字节（u16，小端）记它的长度，
// 读者才知道从文件末尾切多少下来 —— `simhost.ReplayWornLenOffset`。
//
// 它不参与模拟：放录像不需要它。放进容器是为了让一份录像自己就能画出那一局的帽子，
// 不用再回 apid 问当时谁戴着什么。
const (
	maxWornSeats = 8
	maxWornIDs   = 8
	maxWornIDLen = 32
)

func wornIDChar(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-'
}

// EncodeWornBlock 把 `worn[seat]` 写成一块。席位数、件数、id 长度或字符超限就一个字节都不写（nil）。
func EncodeWornBlock(worn [][]string) []byte {
	if len(worn) == 0 || len(worn) > maxWornSeats {
		return nil
	}
	out := []byte{byte(len(worn))}
	for _, ids := range worn {
		if len(ids) > maxWornIDs {
			return nil
		}
		out = append(out, byte(len(ids)))
		for _, id := range ids {
			if len(id) == 0 || len(id) > maxWornIDLen {
				return nil
			}
			for i := 0; i < len(id); i++ {
				if !wornIDChar(id[i]) {
					return nil
				}
			}
			out = append(out, byte(len(id)))
			out = append(out, id...)
		}
	}
	return out
}

// WornList 把撮合器给的"一席一段、id 用 : 连"的表（apid `worn=` 的正文按 , 拆开之后；开局契约里的 `worn`）
// 拆成 `InputOnlyRecorder.SetWorn` 要的一览：空段 = 没戴。写不成一块的（席位太多、id 太长或带别的字符）
// 回 nil —— 调的人当作不知道，录像仍是版本 2。
func WornList(parts []string) [][]string {
	worn := make([][]string, len(parts))
	for seat, part := range parts {
		for id := range strings.SplitSeq(part, ":") {
			if id != "" {
				worn[seat] = append(worn[seat], id)
			}
		}
	}
	if EncodeWornBlock(worn) == nil {
		return nil
	}
	return worn
}

// ParseWornBlock 读一块：席位数、件数、长度、字符、刚好读完，缺一不可。
func ParseWornBlock(block []byte) ([][]string, error) {
	bad := func(at int) error {
		return fmt.Errorf("worms: the worn block does not parse at byte %d of %d", at, len(block))
	}
	if len(block) == 0 {
		return nil, bad(0)
	}
	seats := int(block[0])
	if seats > maxWornSeats {
		return nil, bad(0)
	}
	worn := make([][]string, seats)
	at := 1
	for seat := range worn {
		if at >= len(block) {
			return nil, bad(at)
		}
		n := int(block[at])
		at++
		if n > maxWornIDs {
			return nil, bad(at - 1)
		}
		for i := 0; i < n; i++ {
			if at >= len(block) {
				return nil, bad(at)
			}
			l := int(block[at])
			at++
			if l == 0 || l > maxWornIDLen || at+l > len(block) {
				return nil, bad(at - 1)
			}
			id := block[at : at+l]
			at += l
			for _, b := range id {
				if !wornIDChar(b) {
					return nil, bad(at - l)
				}
			}
			worn[seat] = append(worn[seat], string(id))
		}
	}
	if at != len(block) {
		return nil, bad(at)
	}
	return worn, nil
}

// SplitReplay 按头部说的把一份录像切成头部、帧、内容块和"戴着什么"。版本 1 只有帧；版本 2 帧后是
// 内容块；版本 3 内容块之后还有一块"戴着什么"，而且它必须自己解得开。长度对不上就是错 ——
// 一个被截断或者多了一截的文件不能拿去放。
//
// `content` 在版本 1 是 nil（放的时候用内建内容）；`worn` 在版本 1 / 2 是 nil。
func SplitReplay(in *simhost.Instance, file []byte) (hdr, frames, content []byte, worn [][]string, err error) {
	hdrLen := int(in.Sizes().ReplayHeader)
	if len(file) < hdrLen {
		return nil, nil, nil, nil, fmt.Errorf("worms: the recording is %d bytes, the header alone is %d", len(file), hdrLen)
	}
	hdr, body := file[:hdrLen], file[hdrLen:]
	ver := binary.LittleEndian.Uint16(hdr[simhost.ReplayFormatOffset:])
	wornLen := 0
	switch ver {
	case simhost.ReplayFormatPlain:
	case simhost.ReplayFormatWithWorn:
		wornLen = int(binary.LittleEndian.Uint16(hdr[simhost.ReplayWornLenOffset:]))
		if wornLen == 0 || len(body) < wornLen {
			return nil, nil, nil, nil, fmt.Errorf("worms: the recording is version 3 but its worn block is %d bytes (file has %d after the header)", wornLen, len(body))
		}
		if worn, err = ParseWornBlock(body[len(body)-wornLen:]); err != nil {
			return nil, nil, nil, nil, err
		}
		body = body[:len(body)-wornLen]
	case simhost.ReplayFormatWithContent:
	default:
		return nil, nil, nil, nil, fmt.Errorf("worms: the recording says format version %d, this host reads 1, 2 and 3", ver)
	}
	if ver != 1 {
		n := int(in.Sizes().Content)
		if len(body) < n {
			return nil, nil, nil, nil, fmt.Errorf("worms: the recording is %d bytes, missing its %d-byte replay content block", len(file), n)
		}
		body, content = body[:len(body)-n], body[len(body)-n:]
	}
	if len(body)%InputFrameBytes != 0 {
		return nil, nil, nil, nil, fmt.Errorf("worms: the recording has %d bytes after the header, not a multiple of %d", len(body), InputFrameBytes)
	}
	frames = body
	count := uint32(len(frames) / InputFrameBytes)
	if want := binary.LittleEndian.Uint32(hdr[hdrFrameCount:]); count != want {
		return nil, nil, nil, nil, fmt.Errorf("worms: the recording holds %d frames, its header says %d", count, want)
	}
	// 文件长度向 sim 问（`ReplayFileSize` 是版本 1 的），再加上它不知道的两块。
	want := uint64(in.ReplayFileSize(count)) + uint64(len(content)) + uint64(wornLen)
	if uint64(len(file)) != want {
		return nil, nil, nil, nil, fmt.Errorf("worms: the recording is %d bytes, expected %d for %d frames, content and worn", len(file), want, count)
	}
	return hdr, frames, content, worn, nil
}
