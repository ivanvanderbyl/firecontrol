package firecontrol

import (
	"errors"
	"net"
	"sync"
	"time"
)

const (
	readBufferSize = 128
	timeout        = 3 * time.Second
)

// rpcMu serializes RPCs, because each one binds local UDP port 3300 and a
// second concurrent call would fail with "address already in use".
var rpcMu sync.Mutex

func (f *Fireplace) rpc(command CommandCode, data []byte) (FireplaceData, error) {
	if f.Addr == nil {
		return nil, errors.New("fireplace address is nil")
	}

	rpcMu.Lock()
	defer rpcMu.Unlock()

	conn, err := net.DialUDP("udp4", &net.UDPAddr{Port: fireplacePort}, f.Addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	statusPacket := marshalCommandPacket(command, data)
	_, err = conn.Write(statusPacket)
	if err != nil {
		return nil, err
	}

	conn.SetReadDeadline(time.Now().Add(timeout))
	conn.SetReadBuffer(readBufferSize)

	buffer := make([]byte, readBufferSize)
	n, _, err := conn.ReadFromUDP(buffer)
	if err != nil {
		return nil, err
	}

	resp, err := UnmarshalCommandPacket(buffer[:n])
	if err != nil {
		return nil, err
	}

	payload, err := handleResponse(resp)
	if err != nil {
		return nil, err
	}

	return payload, nil
}
