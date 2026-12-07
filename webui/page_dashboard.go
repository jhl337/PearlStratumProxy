package webui

import (
	"bytes"
	"html/template"
	"sort"
	"time"

	"github.com/Masterminds/sprig/v3"
	"github.com/kataras/iris/v12/context"
	"stratumproxy/config"
	"stratumproxy/connection"
	"stratumproxy/internal/console"
)

// Render each row and its contribution to the summary from the same readings.
type dashboardPool struct {
	Config                                       *config.Pool
	Err                                          error
	Workers, Online, Sampled                     int
	Hashrate                                     connection.Hashrates
	Upstreams                                    []connection.UpstreamStatus
	Accepted, Rejected, Unconfirmed, FeeAccepted int64
}

func readDashboardPool(s *connection.PoolServer, now time.Time) dashboardPool {
	p := dashboardPool{Config: s.Config, Err: s.Err(), Accepted: s.Accepted(), Rejected: s.Rejected(), Unconfirmed: s.Unconfirmed(), FeeAccepted: s.FeeAccepted()}
	workers := *s.GetWorkerList()
	p.Workers = len(workers)
	p.Hashrate = make(connection.Hashrates)
	p.Upstreams = s.UpstreamStatuses()
	for _, w := range workers {
		rates, online := w.ReadRates(now)
		if online {
			p.Online++
		}
		if len(rates) > 0 {
			p.Sampled++
			p.Hashrate.Add(rates)
		}
	}
	return p
}

type dashboardData struct {
	Uptime           int64
	StartISO         string
	StartTimeStr     string
	Version          string
	BuildTime        string
	BuildISO         string
	MinerCount       int
	OnlineMinerCount int
	Accepted         int64
	Rejected         int64
	Unconfirmed      int64

	PoolServersCount int
	ListeningCount   int
	PoolServers      []dashboardPool
	SampleTime       time.Time
}

func readDashboard(now time.Time) dashboardData {
	data := dashboardData{
		Version:      config.GitTag,
		BuildTime:    config.BuildTime,
		Uptime:       int64(now.Sub(config.StartTime) / time.Second),
		StartISO:     config.StartTime.Format(time.RFC3339),
		StartTimeStr: config.StartTime.Format("2006-01-02 15:04:05"),

		SampleTime: now,
	}
	if t, err := time.Parse(time.RFC3339, config.BuildTime); err == nil {
		data.BuildISO = t.Format(time.RFC3339)
		data.BuildTime = t.Local().Format("2006-01-02 15:04:05")
	}

	connection.PoolServers.Range(func(_, s interface{}) bool {
		pool := readDashboardPool(s.(*connection.PoolServer), now)
		data.Accepted += pool.Accepted
		data.Rejected += pool.Rejected
		data.Unconfirmed += pool.Unconfirmed
		data.MinerCount += pool.Workers
		data.OnlineMinerCount += pool.Online
		data.PoolServers = append(data.PoolServers, pool)
		if pool.Err == nil {
			data.ListeningCount++
		}
		return true
	})

	data.PoolServersCount = len(data.PoolServers)
	sort.Slice(data.PoolServers, func(i, j int) bool { return data.PoolServers[i].Config.Name < data.PoolServers[j].Config.Name })
	return data
}

var dashboardTemplate = template.Must(template.New("dashboard").Funcs(sprig.FuncMap()).Funcs(funcMap).ParseFS(pageTemplate, "template/page/dashboard.gohtml"))

func dashboardSnapshot(ctx *context.Context) {
	var b bytes.Buffer
	if err := dashboardTemplate.ExecuteTemplate(&b, "dashboard_live", readDashboard(time.Now())); err != nil {
		console.Admin.Errorf("仪表盘快照渲染失败：%v", err)
		ctx.StopWithStatus(500)
		return
	}
	ctx.ContentType("text/html; charset=utf-8")
	_, _ = ctx.Write(b.Bytes())
}

func pageDashboard(context *context.Context) {
	page := page{
		Pages:  []string{"layout/base", "page/dashboard"},
		Writer: context.ResponseWriter(),
		Data:   readDashboard(time.Now()),
	}

	err := page.Build()
	if err != nil {
		console.Admin.Errorf("仪表盘渲染失败：%v", err)
		return
	}
}
