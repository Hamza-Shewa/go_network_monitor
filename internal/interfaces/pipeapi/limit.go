package pipeapi

import (
	"net"
	"sync"
)

// maxConnections is far above what trays and windows need. Each connection costs
// the service memory.
const maxConnections = 64

// limitListener accepts a new connection only when fewer than the allowed number
// are open.
type limitListener struct {
	net.Listener
	open   chan struct{} // one element per open connection
	closed chan struct{}
	once   sync.Once
}

func limit(listener net.Listener, connections int) net.Listener {
	return &limitListener{Listener: listener, open: make(chan struct{}, connections), closed: make(chan struct{})}
}

func (l *limitListener) Accept() (net.Conn, error) {
	select {
	case l.open <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}
	conn, err := l.Listener.Accept()
	if err != nil {
		<-l.open
		return nil, err
	}
	return &limitedConn{Conn: conn, release: sync.OnceFunc(func() { <-l.open })}, nil
}

func (l *limitListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

type limitedConn struct {
	net.Conn
	release func()
}

func (c *limitedConn) Close() error {
	defer c.release()
	return c.Conn.Close()
}
