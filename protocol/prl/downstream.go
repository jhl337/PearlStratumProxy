package prl

import (
	"errors"

	"github.com/goccy/go-json"
	"stratumproxy/config"
)

var MethodNotMatchErr = errors.New("method not match")

// RequestSubscribe {"id":1,"method":"mining.subscribe","params":["SRBMiner/x"]}
// 注意：Kryptex PRL 矿池对 subscribe 永远不回包（实测），订阅只是走个形式
type RequestSubscribe struct {
	Id     int      `json:"id"`
	Method string   `json:"method"`
	Params []string `json:"params"`
}

func (r *RequestSubscribe) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r *RequestSubscribe) Valid() error {
	if r.Method != "mining.subscribe" {
		return MethodNotMatchErr
	}
	return nil
}

// RequestAuthorize {"id":2,"method":"mining.authorize","params":{"wallet":"xxx","agent":"SRBMiner"}}
// 兼容标准 stratum 的 list 形式 ["wallet.worker","x"]
// SRBMiner 发的是 dict 形式，普通 stratum 矿机发 list 形式
type RequestAuthorize struct {
	Id        int         `json:"id"`
	Method    string      `json:"method"`
	RawParams interface{} `json:"-"`
}

type authorizeRaw struct {
	Id     int         `json:"id"`
	Method string      `json:"method"`
	Params interface{} `json:"params"`
}

func (r *RequestAuthorize) Parse(data []byte) error {
	var raw authorizeRaw
	if err := json.Unmarshal(data, &raw); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	r.Id = raw.Id
	r.Method = raw.Method
	r.RawParams = raw.Params
	return nil
}

// Wallet 从 params 提取钱包（两种格式都吃）
func (r *RequestAuthorize) Wallet() string {
	if m, ok := r.RawParams.(map[string]interface{}); ok {
		if w, ok2 := m["wallet"].(string); ok2 {
			return w
		}
	}
	if arr, ok := r.RawParams.([]interface{}); ok && len(arr) > 0 {
		if s, ok2 := arr[0].(string); ok2 {
			return s
		}
	}
	return ""
}

// Agent 从 params 提取 agent
func (r *RequestAuthorize) Agent() string {
	if m, ok := r.RawParams.(map[string]interface{}); ok {
		if a, ok2 := m["agent"].(string); ok2 {
			return a
		}
	}
	return ""
}

func (r *RequestAuthorize) Valid() error {
	if r.Method != "mining.authorize" {
		return MethodNotMatchErr
	}
	if r.Wallet() == "" {
		return errors.New("empty wallet")
	}
	return nil
}

// RequestSubmit {"id":3,"method":"mining.submit","params":{...}}
// params 兼容 dict 形式（kryptex: {"worker":..,"job_id":..,...}）
// 和 list 形式（标准 stratum: ["worker","job_id",...]）
type RequestSubmit struct {
	Id        int         `json:"id"`
	Method    string      `json:"method"`
	RawParams interface{} `json:"-"`
}

type submitRaw struct {
	Id     int         `json:"id"`
	Method string      `json:"method"`
	Params interface{} `json:"params"`
}

func (r *RequestSubmit) Parse(data []byte) error {
	var raw submitRaw
	if err := json.Unmarshal(data, &raw); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	r.Id = raw.Id
	r.Method = raw.Method
	r.RawParams = raw.Params
	return nil
}

// JobId 提取 job_id（dict: params.job_id / list: params[1]）
func (r *RequestSubmit) JobId() string {
	if m, ok := r.RawParams.(map[string]interface{}); ok {
		if v, ok2 := m["job_id"].(string); ok2 {
			return v
		}
	}
	if arr, ok := r.RawParams.([]interface{}); ok && len(arr) >= 2 {
		if s, ok2 := arr[1].(string); ok2 {
			return s
		}
	}
	return ""
}

func (r *RequestSubmit) Valid() error {
	if r.Method != "mining.submit" {
		return MethodNotMatchErr
	}
	if r.JobId() == "" {
		return errors.New("job_id missing")
	}
	return nil
}

// BuildRewritten 构造重写 worker 后发给上游的 submit 包
// 迁移自 poolproxy.py 的 _submit_prl：worker 字段重写为目标上游的登录钱包
func (r RequestSubmit) BuildRewritten(workerLogin string) []byte {
	var params interface{}
	switch p := r.RawParams.(type) {
	case map[string]interface{}:
		m := make(map[string]interface{}, len(p))
		for k, v := range p {
			m[k] = v
		}
		m["worker"] = workerLogin
		params = m
	case []interface{}:
		arr := make([]interface{}, len(p))
		copy(arr, p)
		if len(arr) > 0 {
			arr[0] = workerLogin
		}
		params = arr
	default:
		params = p
	}
	b, _ := json.Marshal(map[string]interface{}{
		"id":     1,
		"method": "mining.submit",
		"params": params,
	})
	return append(b, '\n')
}

// ResponseGeneral 通用响应
type ResponseGeneral struct {
	Id     int         `json:"id"`
	Result interface{} `json:"result,omitempty"`
	Error  interface{} `json:"error,omitempty"`
}

func (r *ResponseGeneral) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r ResponseGeneral) Build() ([]byte, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return []byte{}, err
	}
	b = append(b, '\n')
	return b, nil
}

// NotifyJob mining.notify 推送 {"id":0,"method":"mining.notify","params":{...}}
type NotifyJob struct {
	Id     int                    `json:"id"`
	Method string                 `json:"method"`
	Params map[string]interface{} `json:"params"`
}

func (r *NotifyJob) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r *NotifyJob) Valid() error {
	if r.Method != "mining.notify" {
		return MethodNotMatchErr
	}
	if r.Params["job_id"] == nil {
		return errors.New("job_id missing")
	}
	return nil
}

// SetDifficulty mining.set_difficulty {"id":null,"method":"mining.set_difficulty","params":[12345.6]}
type SetDifficulty struct {
	Id     int       `json:"id"`
	Method string    `json:"method"`
	Params []float64 `json:"params"`
}

func (r *SetDifficulty) Parse(data []byte) error {
	if err := json.Unmarshal(data, r); err != nil {
		return errors.New(err.Error() + " | raw: " + string(data))
	}
	return nil
}

func (r *SetDifficulty) Valid() error {
	if r.Method != "mining.set_difficulty" {
		return MethodNotMatchErr
	}
	if len(r.Params) == 0 {
		return errors.New("difficulty missing")
	}
	return nil
}

// MakeSubscribePacket 构造上游 subscribe（矿池不回包，fire-and-forget）
func MakeSubscribePacket(id int, agent string) []byte {
	if agent == "" {
		agent = config.DefaultAgent
	}
	b, _ := json.Marshal(map[string]interface{}{
		"id":     id,
		"method": "mining.subscribe",
		"params": []string{agent},
	})
	return append(b, '\n')
}

// MakeAuthorizePacket 构造上游 authorize（kryptex dict 格式）
func MakeAuthorizePacket(id int, wallet, agent string) []byte {
	if agent == "" {
		agent = config.DefaultAgent
	}
	b, _ := json.Marshal(map[string]interface{}{
		"id":     id,
		"method": "mining.authorize",
		"params": map[string]interface{}{
			"wallet": wallet,
			"agent":  agent,
		},
	})
	return append(b, '\n')
}

// MakeNotifyPacket 构造 mining.notify（抽水切换时补推缓存任务）
func MakeNotifyPacket(params map[string]interface{}) []byte {
	b, _ := json.Marshal(map[string]interface{}{
		"id":     nil,
		"method": "mining.notify",
		"params": params,
	})
	return append(b, '\n')
}

// MakeSetDifficultyPacket 构造 mining.set_difficulty（抽水切换时先推难度再推任务）
func MakeSetDifficultyPacket(diff float64) []byte {
	b, _ := json.Marshal(map[string]interface{}{
		"id":     nil,
		"method": "mining.set_difficulty",
		"params": []float64{diff},
	})
	return append(b, '\n')
}
