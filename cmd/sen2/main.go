package main

import (
	"flag"
	"log"
	"os"

	"github.com/charadev96/sen2/internal/launcher"
)

func main() {
	defaultAddr := ":8080"
	if v := os.Getenv("SEN2_ADDR"); v != "" {
		defaultAddr = v
	}
	defaultConfig := "data/config.yaml"
	if v := os.Getenv("SEN2_CONFIG"); v != "" {
		defaultConfig = v
	}

	cfgPath := flag.String("config", defaultConfig, "path to sen2 config yaml")
	savesDir := flag.String("saves", "data/saves", "directory for saved matches")
	addr := flag.String("addr", defaultAddr, "listen address for built server")
	buildOnly := flag.Bool("build-only", false, "build the server binary without starting it")
	flag.Parse()

	err := launcher.Run(launcher.Options{
		ConfigPath: *cfgPath,
		SavesDir:   *savesDir,
		Addr:       *addr,
		BuildOnly:  *buildOnly,
	})
	if err != nil {
		log.Fatal(err)
	}
}
