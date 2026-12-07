package xmr

import (
	"errors"
	"github.com/goccy/go-json"
)

var MethodNotMatchErr = errors.New("method not match")

// RequestLogin 矿机登录 {"id":1,"jsonrpc":"2.0","method":"login","params":{"login":"wallet.worker","pass":"x","agent":"XMRig/6.x"}}
type RequestLogin struct {
	Id      int    `json:"id"`
	Jsonrpc string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  struct {
		Login string `json:"login"`
		Pass  string `json:"pass"`
		Rigid string `json:"rigid"`
		Agent string `json:"agent"`
	} `json:"params"`
}

func (r *RequestLogin) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r *RequestLogin) Valid() error {
	if r.Method != "login" {
		return MethodNotMatchErr
	}
	if r.Params.Login == "" {
		return errors.New("empty login")
	}
	return nil
}

// RequestSubmit 矿机份额提交
type RequestSubmit struct {
	Id      int    `json:"id"`
	Jsonrpc string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  struct {
		Id     string `json:"id"`
		JobId  string `json:"job_id"`
		Nonce  string `json:"nonce"`
		Result string `json:"result"`
	} `json:"params"`
}

func (r *RequestSubmit) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r *RequestSubmit) Valid() error {
	if r.Method != "submit" {
		return MethodNotMatchErr
	}
	if r.Params.JobId == "" || r.Params.Nonce == "" || r.Params.Result == "" {
		return errors.New("submit params incomplete")
	}
	return nil
}

func (r RequestSubmit) Build() ([]byte, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return []byte{}, err
	}
	b = append(b, '\n')
	return b, nil
}

// RequestKeepalived {"id":1,"jsonrpc":"2.0","method":"keepalived","params":{"id":"session"}}
type RequestKeepalived struct {
	Id     int    `json:"id"`
	Method string `json:"method"`
}

// ResponseGeneral 通用响应（submit/keepalived 的上游回复）
type ResponseGeneral struct {
	Id      int         `json:"id"`
	Jsonrpc string      `json:"jsonrpc"`
	Result  interface{} `json:"result,omitempty"`
	Error   interface{} `json:"error,omitempty"`
}

func (r *ResponseGeneral) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r ResponseGeneral) Build() ([]byte, error) {
	if r.Jsonrpc == "" {
		r.Jsonrpc = "2.0"
	}
	b, err := json.Marshal(r)
	if err != nil {
		return []byte{}, err
	}
	b = append(b, '\n')
	return b, nil
}

// ResponseLogin 上游 login 响应 {"id":1,"jsonrpc":"2.0","result":{"id":"conn-id","job":{...},"status":"OK"}}
type ResponseLogin struct {
	Id      int    `json:"id"`
	Jsonrpc string `json:"jsonrpc"`
	Result  struct {
		Id     string                 `json:"id"`
		Job    map[string]interface{} `json:"job,omitempty"`
		Status string                 `json:"status"`
	} `json:"result"`
	Error interface{} `json:"error"`
}

func (r *ResponseLogin) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r ResponseLogin) Build() ([]byte, error) {
	if r.Jsonrpc == "" {
		r.Jsonrpc = "2.0"
	}
	b, err := json.Marshal(r)
	if err != nil {
		return []byte{}, err
	}
	b = append(b, '\n')
	return b, nil
}

// NotifyJob job 推送 {"jsonrpc":"2.0","method":"job","params":{"job_id":..,"blob":..,"target":..}}
type NotifyJob struct {
	Jsonrpc string                 `json:"jsonrpc"`
	Method  string                 `json:"method"`
	Params  map[string]interface{} `json:"params"`
}

func (r *NotifyJob) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r *NotifyJob) Valid() error {
	if r.Method != "job" {
		return MethodNotMatchErr
	}
	if r.Params["job_id"] == nil {
		return errors.New("job_id missing")
	}
	return nil
}

// MakeLoginPacket 构造发给上游的 login 包
func MakeLoginPacket(id int, login, agent string) []byte {
	b, _ := json.Marshal(map[string]interface{}{
		"id":      id,
		"jsonrpc": "2.0",
		"method":  "login",
		"params": map[string]interface{}{
			"login": login,
			"pass":  "x",
			"rigid": "",
			"agent": agent,
		},
	})
	return append(b, '\n')
}

// MakeSubmitPacket 构造发给上游的 submit 包（重写 session id）
func MakeSubmitPacket(id int, sessionId, jobId, nonce, result string) []byte {
	b, _ := json.Marshal(map[string]interface{}{
		"id":      id,
		"jsonrpc": "2.0",
		"method":  "submit",
		"params": map[string]interface{}{
			"id":     sessionId,
			"job_id": jobId,
			"nonce":  nonce,
			"result": result,
		},
	})
	return append(b, '\n')
}

// MakeJobNotifyPacket 构造 job 通知包（切换抽水时把上游缓存的任务立刻推给矿机）
func MakeJobNotifyPacket(params map[string]interface{}) []byte {
	b, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"method":  "job",
		"params":  params,
	})
	return append(b, '\n')
}
