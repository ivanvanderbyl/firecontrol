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

	// Skip replies that do not answer this command, such as a status reply that
	// arrived after an earlier request timed out.
	buffer := make([]byte, readBufferSize)
	for {
		n, _, err := conn.ReadFromUDP(buffer)
		if err != nil {
			return nil, err
		}

		resp, err := UnmarshalCommandPacket(buffer[:n])
		if err != nil || resp.CommandID != expectedResponse[command] {
			continue
		}

		return handleResponse(resp)
	}
}

// expectedResponse maps each command sent by rpc to the reply that answers it.
var expectedResponse = map[CommandCode]CommandCode{
	CommandStatusPlease:   ResponseStatus,
	CommandPowerOn:        ResponsePowerOnAck,
	CommandPowerOff:       ResponsePowerOffAck,
	CommandSetTemperature: ResponseTemperatureAck,
}
