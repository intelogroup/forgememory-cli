package ipc

import (
	"encoding/json"
	"fmt"
	"net"
)

// WriteAck tells a hook whether its event was stored, so it only falls back to
// the outbox when the event would otherwise be lost.
func WriteAck(conn net.Conn, stored error) error {
	ack := map[string]string{"type": "ack", "status": "accepted"}
	if stored != nil {
		ack = map[string]string{"type": "ack", "status": "rejected", "error": stored.Error()}
	}
	return json.NewEncoder(conn).Encode(ack)
}

func awaitAck(conn net.Conn) error {
	var ack struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.NewDecoder(conn).Decode(&ack); err != nil {
		return fmt.Errorf("read daemon acknowledgement: %w", err)
	}
	if ack.Type != "ack" || ack.Status != "accepted" {
		if ack.Error != "" {
			return fmt.Errorf("daemon rejected event: %s", ack.Error)
		}
		return fmt.Errorf("daemon returned invalid acknowledgement")
	}
	return nil
}
