package wire

import (
	"bufio"
	"fmt"
	"net"
	"sync"
	"time"
)

// Conn 是一条能收发信封的双向连接。
//
// ## 为什么它只是 net.Conn 上薄薄的一层
//
// 因为 §总纲 ② 的后半：「传输层、数据库这些地方用成熟工具」。分帧、缓冲、
// 超时都交给 `net` 和 `bufio`，这里加的只有那 8 个字节的信封和一把写锁。
//
// 真实的 `Transport` 抽象（WebSocket、KCP、QUIC）在这一刀里**不存在**：
// 唯一的实现是 TCP，唯一的第二个实现是 `net.Pipe`（给 go test 用）。
// §18.6 说接口定义现在写、实现等第二个游戏再写 —— 而一个只有一种实现的
// 接口如果再配上三个空壳实现，那三个空壳就是将来的债。
type Conn interface {
	// Send 发一帧。可以从任意 goroutine 调（内部有写锁）。
	Send(f Frame) error
	// Recv 收一帧。**只许一个 goroutine 调。**
	//
	// 返回的 `Frame.Payload` 指向这条连接的读缓冲，下一次 `Recv` 会覆盖它。
	// 要留着用就自己拷 —— 每 tick 一次 20 字节的分配乘以房间数，正是
	// §3.1b 要排除的那种开销。
	Recv() (Frame, error)
	// SetDeadlines 设读写超时。零值 = 不超时。
	SetDeadlines(read, write time.Duration)
	Close() error
	// Peer 是给日志用的对端标识。
	Peer() string
}

type conn struct {
	raw net.Conn
	br  *bufio.Reader
	bw  *bufio.Writer

	// 写锁。广播是从房间那个 goroutine 发的，而 `Reject` 可能从读
	// goroutine 发 —— 两条路同时写一条 TCP 流会把信封交错在一起，
	// 而症状是对端解出一个合法但错位的长度前缀。
	wmu sync.Mutex
	// 编码缓冲，和 wmu 一起用。复用它是为了"每 tick 零分配"。
	wbuf []byte

	rbuf []byte

	rto, wto time.Duration
}

// NewConn 把一条 net.Conn 包成能收发信封的连接。
func NewConn(raw net.Conn) Conn {
	return &conn{
		raw:  raw,
		br:   bufio.NewReaderSize(raw, 64<<10),
		bw:   bufio.NewWriterSize(raw, 64<<10),
		wbuf: make([]byte, 0, 2<<10),
		rbuf: make([]byte, 0, 2<<10),
	}
}

func (c *conn) SetDeadlines(read, write time.Duration) { c.rto, c.wto = read, write }

func (c *conn) Send(f Frame) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.wto > 0 {
		if err := c.raw.SetWriteDeadline(time.Now().Add(c.wto)); err != nil {
			return err
		}
	}
	c.wbuf = Encode(c.wbuf[:0], f)
	if _, err := c.bw.Write(c.wbuf); err != nil {
		return err
	}
	// 每一帧都 flush。
	//
	// 不攒批是刻意的：攒批能省几次 syscall，但它会把"确认窗口"这件事的
	// 延迟变成一个**取决于后面还有没有消息**的数 —— 而那种延迟在一局
	// 结束前的最后一条 `Confirm` 上会变成永久挂起。
	// `Confirm` 是 10 Hz、一帧几十字节，省那几次 syscall 买不到任何东西。
	return c.bw.Flush()
}

func (c *conn) Recv() (Frame, error) {
	if c.rto > 0 {
		if err := c.raw.SetReadDeadline(time.Now().Add(c.rto)); err != nil {
			return Frame{}, err
		}
	}
	f, buf, err := readFrame(c.br, c.rbuf)
	c.rbuf = buf
	return f, err
}

func (c *conn) Close() error { return c.raw.Close() }
func (c *conn) Peer() string { return c.raw.RemoteAddr().String() }

// Listen 在 addr 上监听。返回的是裸 net.Listener —— 调用方拿到 net.Conn
// 之后自己 `NewConn`，因为服务端还要在包装之前看一眼 RemoteAddr
// （拒绝连接时的日志）。
func Listen(addr string) (net.Listener, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("wire: listen %s: %w", addr, err)
	}
	return l, nil
}

// Dial 连上一个 roomd。
func Dial(addr string, timeout time.Duration) (Conn, error) {
	raw, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("wire: dial %s: %w", addr, err)
	}
	// Nagle 关掉。开着的话，一条 20 字节的 `Intent` 会在内核里等一个
	// ACK 才发出去 —— 那是 40 毫秒级的额外延迟，而这整套确认窗口的
	// 预算只有 100 毫秒。
	if tcp, ok := raw.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
	}
	return NewConn(raw), nil
}

// Pipe 是内存里的一对连接，**给 go test 用**。
//
// 用 `net.Pipe` 而不是自己写一对 channel：那样这两端走的就是和 TCP
// 完全同一份分帧代码（`readFrame` / `Encode`），于是"loopback 下过了
// TCP 下不过"这类 bug 不可能存在 —— 而一个自己写的内存传输恰恰会
// 绕开分帧，也就绕开了这个 package 里唯一会出错的那部分。
func Pipe() (Conn, Conn) {
	a, b := net.Pipe()
	return NewConn(a), NewConn(b)
}
