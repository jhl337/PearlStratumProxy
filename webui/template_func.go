package webui

import (
	"html/template"
	"stratumproxy/config"
	"stratumproxy/connection"
	"time"
)

func coinLabel(coin string) string {
	switch coin {
	case "auto":
		return "自动"
	case "moneroocean", "xmr":
		return "XMR"
	case "xtmrx":
		return "XTM-RX"
	case "prl":
		return "PRL"
	}
	return coin
}

var funcMap = template.FuncMap{
	"listener_certificates": config.CertificateList,
	"tls_profiles":          func() []string { return config.TLSProfileList },
	"coin_label":            coinLabel,
	"pool_page":             poolPageURL,
	"worker_hashrate": func(m *connection.WorkerMiner) string {
		rates, _ := m.ReadRates(time.Now())
		return rates.String()
	},
	"get_pool_worker_list": func(pool *connection.PoolServer) *[]*connection.WorkerMiner {
		return pool.GetWorkerList()
	},
	"get_miner_conn": func(m *connection.WorkerMiner) *[]*connection.DownstreamClient {
		return m.DownstreamClients.Copy()
	},
	"get_miner_share_stats": func(m *connection.WorkerMiner) []int64 {
		stats := make([]int64, 0, 3)
		stats = append(stats, m.TimeIntervalShareStats.GetStats(15*time.Minute).GetShare())
		stats = append(stats, m.TimeIntervalShareStats.GetStats(30*time.Minute).GetShare())
		stats = append(stats, m.TimeIntervalShareStats.GetStats(60*time.Minute).GetShare())
		return stats
	},
	"unix_time": func(i time.Time) string {
		return i.Format("2006-01-02 15:04:05")
	},
	"f_greater": func(a, b float64) bool {
		return a > b
	},
	"time_since": func(i time.Time) string {
		if i.Unix() == 0 {
			return "-"
		}
		return time.Since(i).String()
	},
}
