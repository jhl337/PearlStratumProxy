package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Frame retains the original envelope as well as its fields. Some miner implementations
// read optional negotiation fields in wire order. Never reorder an upstream reply or job.
type Frame struct {
	Bytes  []byte
	Fields Message
}

func (f Frame) Encode(m Message) ([]byte, error) {
	if len(f.Bytes) == 0 || len(f.Fields) != len(m) {
		return json.Marshal(m)
	}
	changes := Message{}
	for k, v := range m {
		old, ok := f.Fields[k]
		if !ok {
			return json.Marshal(m)
		}
		if !bytes.Equal(old, v) {
			changes[k] = v
		}
	}
	if len(changes) == 0 {
		return f.Bytes, nil
	}
	dec := json.NewDecoder(bytes.NewReader(f.Bytes))
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	last := 0
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var old json.RawMessage
		if err = dec.Decode(&old); err != nil {
			return nil, err
		}
		v, ok := changes[k.(string)]
		if !ok {
			continue
		}
		end := int(dec.InputOffset())
		out.Write(f.Bytes[last : end-len(old)])
		out.Write(v)
		last = end
		delete(changes, k.(string))
		if len(changes) == 0 {
			break
		}
	}
	if len(changes) != 0 {
		return nil, fmt.Errorf("Stratum frame fields changed during relay")
	}
	out.Write(f.Bytes[last:])
	return out.Bytes(), nil
}
