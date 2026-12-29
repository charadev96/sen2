package main

import (
	"github.com/alexflint/go-arg"

	"github.com/charadev96/sen2/internal/launcher"
	"github.com/charadev96/sen2/internal/log"
)

type args struct {
	Config    string `arg:"-c,--config,env:SEN2_CONFIG" default:"data/config.yaml" placeholder:"PATH" help:"path to config file"`
	Saves     string `arg:"-s,--saves,env:SEN2_SAVES" default:"data/saves" placeholder:"PATH" help:"directory for saved matches"`
	Addr      string `arg:"-a,--addr,env:SEN2_ADDR" default:":8080" help:"listen address"`
	LAN       bool   `arg:"-l,--lan,env:SEN2_LAN" help:"allow LAN access"`
	Test      bool   `arg:"-t,--test" help:"run opponent tests before building"`
	BuildOnly bool   `arg:"-b,--build-only" help:"build the server binary without starting it"`
}

func (args) Description() string {
	return "A turn-based combat engine with LLM agents\n"
}

func main() {
	var a args
	arg.MustParse(&a)

	err := launcher.Run(launcher.Options{
		ConfigPath: a.Config,
		SavesDir:   a.Saves,
		Addr:       a.Addr,
		LAN:        a.LAN,
		Test:       a.Test,
		BuildOnly:  a.BuildOnly,
	})
	if err != nil {
		log.Fatal(err)
	}
}
