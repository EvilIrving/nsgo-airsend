package drop

import (
	"io"
	"net"
	"sync"
	"time"
)

type dualMux struct {
	base    net.Listener
	tlsLn   *chanListener
	plainLn *chanListener
	once    sync.Once
}

func newDualMux(base net.Listener) *dualMux {
	m := &dualMux{
		base:    base,
		tlsLn:   newChanListener(base.Addr()),
		plainLn: newChanListener(base.Addr()),
	}
	go m.acceptLoop()
	return m
}

func (m *dualMux) acceptLoop() {
	for {
		conn, err := m.base.Accept()
		if err != nil {
			m.Close()
			return
		}
		go m.dispatch(conn)
	}
}

func (m *dualMux) dispatch(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var first [1]byte
	n, err := io.ReadFull(conn, first[:])
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil || n == 0 {
		_ = conn.Close()
		return
	}
	pc := &peekedConn{Conn: conn, first: first[0], unread: true}
	if first[0] == 0x16 {
		m.tlsLn.push(pc)
	} else {
		m.plainLn.push(pc)
	}
}

func (m *dualMux) Close() {
	m.once.Do(func() {
		_ = m.base.Close()
		_ = m.tlsLn.Close()
		_ = m.plainLn.Close()
	})
}

type peekedConn struct {
	net.Conn
	first  byte
	unread bool
}

func (p *peekedConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if p.unread {
		p.unread = false
		b[0] = p.first
		return 1, nil
	}
	return p.Conn.Read(b)
}

type chanListener struct {
	addr net.Addr
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{
		addr: addr,
		ch:   make(chan net.Conn, 64),
		done: make(chan struct{}),
	}
}

func (l *chanListener) push(c net.Conn) {
	select {
	case <-l.done:
		_ = c.Close()
	case l.ch <- c:
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c, ok := <-l.ch:
		if !ok {
			return nil, net.ErrClosed
		}
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() {
		close(l.done)
	})
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }
