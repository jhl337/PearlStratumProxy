// Package protocol preserves extension fields and exact JSON numbers while relaying Stratum.
package protocol

import (
	"encoding/json"
	"strings"
)

type Message map[string]json.RawMessage

func Raw(v interface{}) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
func Text(v json.RawMessage) string    { var s string; _ = json.Unmarshal(v, &s); return s }
func Object(v json.RawMessage) Message { var o Message; _ = json.Unmarshal(v, &o); return o }
func (m Message) Clone() Message {
	n := Message{}
	for k, v := range m {
		n[k] = v
	}
	return n
}
func (m Message) Method() string { return Text(m["method"]) }
func Detect(method string) string {
	if method == "login" {
		return "xmr"
	}
	if strings.HasPrefix(method, "mining.") {
		return "prl"
	}
	return ""
}
func (m Message) Failed() bool { return len(m["error"]) != 0 && string(m["error"]) != "null" }
func (m Message) Accepted(coin string) bool {
	if m.Failed() {
		return false
	}
	if coin == "prl" {
		return string(m["result"]) == "true"
	}
	return strings.EqualFold(Text(Object(m["result"])["status"]), "OK")
}

// Field handles the named Pearl and CryptoNote dialects as well as positional Pearl requests.
func Field(raw json.RawMessage, key string, index int) json.RawMessage {
	if o := Object(raw); o != nil {
		return o[key]
	}
	var a []json.RawMessage
	if index >= 0 && json.Unmarshal(raw, &a) == nil && index < len(a) {
		return a[index]
	}
	return nil
}
func SetField(raw json.RawMessage, key string, index int, v json.RawMessage) json.RawMessage {
	if o := Object(raw); o != nil {
		o[key] = v
		return Raw(o)
	}
	var a []json.RawMessage
	if index >= 0 && json.Unmarshal(raw, &a) == nil && index < len(a) {
		a[index] = v
		return Raw(a)
	}
	return raw
}
func Login(m Message) string {
	key := "wallet"
	if m.Method() == "login" {
		key = "login"
	}
	return Text(Field(m["params"], key, 0))
}
func JobID(params json.RawMessage, index int) string { return Text(Field(params, "job_id", index)) }
