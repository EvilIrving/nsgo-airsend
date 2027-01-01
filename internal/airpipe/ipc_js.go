//go:build js

package airpipe

import "errors"

type IPCServer struct{}

func (b *Bus) StartIPCServer(string) (*IPCServer, error) {
	return nil, errors.New("airpipe: ipc socket unavailable on web")
}

func (s *IPCServer) SetHooks(IPCHooks) {}

func (s *IPCServer) Close() {}
