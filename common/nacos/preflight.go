package nacos

import (
	"flag"
	"fmt"
	"os"
)

// CheckConfigFlag is called before flag.Parse by each service process. It
// leaves all existing flags and environment-based Nacos configuration intact.
func CheckConfigFlag() *bool {
	return flag.Bool("check-config", false, "load and validate Nacos configuration, then exit before starting services")
}

// MustLoadServiceForStart runs exactly the production startup config loader,
// including ApplyInfra, validation and temporary cache cleanup. A false return
// instructs the caller to exit before creating listeners, ServiceContext,
// service registration, database clients or background workers.
func MustLoadServiceForStart(checkOnly bool, dataID string, target StartupConfig, infraTarget ...any) bool {
	if checkOnly {
		if err := LoadService(dataID, target, infraTarget...); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("service %q configuration validation passed\n", dataID)
		return false
	}
	MustLoadService(dataID, target, infraTarget...)
	return true
}
