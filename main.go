package main

import (
	"errors"
	"flag"
	"fmt"
	log "github.com/sirupsen/logrus"
	"io/ioutil"
	"os"
	"os/signal"
	"stratumproxy/config"
	"stratumproxy/connection"
	"stratumproxy/internal/console"
	"stratumproxy/webui"
	"syscall"
)

var profileType string

func main() {
	log.SetFormatter(console.Formatter{})

	flag.StringVar(&config.ConfigFile, "config", "config.yml", "配置文件路径")
	flag.StringVar(&profileType, "profile", "", "性能监控")
	migrateOnly := flag.Bool("migrate-auth", false, "仅迁移管理密码并退出，不启动服务")
	flag.Parse()

	// 初始化
	InitMain()
	defer DeferMain()

	console.System.Infof("StratumProxy %s", config.GitTag)
	console.Config.Infof("读取配置：%s", config.ConfigFile)
	_, err := os.Stat(config.ConfigFile)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		example, _ := config.ExampleConfigFile.ReadFile("config.example.yml")
		err = ioutil.WriteFile(config.ConfigFile, example, 0600)
		if err != nil {
			console.Config.Fatalf("无法写入 %s：%v", config.ConfigFile, err)
			return
		}
	}

	initial, err := config.LoadConfig(config.ConfigFile)
	if err != nil {
		console.Config.Fatalf("无法读取 %s：%v", config.ConfigFile, err)
		return
	}

	if initial != "" {
		fmt.Fprintf(os.Stderr, "首次登录管理密码（仅显示一次）：%s\n", initial)
	}
	if *migrateOnly {
		return
	}
	// 启动矿池
	for _, pool := range config.GlobalConfig.Pools {
		server, err := connection.NewPoolServer(pool)
		if err != nil {
			console.Config.Errorf("矿池 %s 配置无效：%v", pool.Name, err)
			continue
		}

		_ = server.Start() // The listener logs the result for both startup and WebUI requests.
	}

	go func() {
		console.Admin.Infof("启动管理面板，监听地址：%s", config.GlobalConfig.WebUI.Bind)
		if err := webui.StartWebServer(); err != nil {
			console.Admin.Fatalf("管理面板启动失败（%s）：%v", config.GlobalConfig.WebUI.Bind, err)
		}
	}()
	chSig := make(chan os.Signal, 1)
	signal.Notify(chSig, syscall.SIGINT, syscall.SIGTERM)
	console.System.Infof("收到 %s 信号，正在退出", <-chSig)

	console.Config.Infof("保存配置：%s", config.ConfigFile)
	err = config.SaveConfig(config.ConfigFile)
	if err != nil {
		console.Config.Errorf("无法保存 %s：%v", config.ConfigFile, err)
		return
	}
}
