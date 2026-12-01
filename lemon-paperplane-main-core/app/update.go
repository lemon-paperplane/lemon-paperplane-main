package app

import (
	"flag"
	"fmt"
	"net/http"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/i18n"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/paths"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/update"
)

// runUpdate：paperplane update [--check]。内核在跑时交给内核（它会停掉运行、升级并重启）；
// 没在跑时在本进程里查、下载并替换（Linux 无头版直接换掉这个可执行文件）。
func runUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	checkOnly := fs.Bool("check", false, "only check and download, don't install")
	_ = fs.Parse(args)
	fmt.Println(i18n.T("update.cli.checking"))
	if rt, err := readRuntime(); err == nil && ping(rt) {
		c := &client{rt: rt, hc: &http.Client{Timeout: 30 * time.Second}}
		var st update.Status
		if err := c.call("update.check", map[string]any{}, &st); err != nil {
			return err
		}
		time.Sleep(700 * time.Millisecond)
		for {
			if err := c.call("update.status", map[string]any{}, &st); err != nil {
				return err
			}
			if st.State != update.StateChecking && st.State != update.StateDownloading {
				break
			}
			printProgress(st)
			time.Sleep(time.Second)
		}
		return finishUpdate(st, *checkOnly, func() error {
			return c.call("update.apply", map[string]any{"relaunch": "background"}, &st)
		})
	}
	layout, err := paths.New(paths.DataDir())
	if err != nil {
		return err
	}
	m := update.New(update.Options{DataDir: layout.Root, Exe: exePath(), Version: Version, Headless: Embedded != nil,
		Publish: func(s update.Status) {
			if s.State == update.StateDownloading {
				printProgress(s)
			}
		}})
	m.RunCheck()
	return finishUpdate(m.Status(), *checkOnly, func() error { return m.Apply("background") })
}

func printProgress(st update.Status) {
	if st.State == update.StateDownloading && st.Latest != nil {
		fmt.Printf("\r%s", i18n.T("update.cli.downloading", st.Latest.Version, st.Source, fmt.Sprintf("%.0f", st.Percent)))
	}
}

func finishUpdate(st update.Status, checkOnly bool, apply func() error) error {
	fmt.Println()
	latest := ""
	if st.Latest != nil {
		latest = st.Latest.Version
	}
	switch st.State {
	case update.StateUpToDate:
		fmt.Println(i18n.T("update.cli.upToDate", st.Current))
	case update.StateAvailable:
		fmt.Println(i18n.T("update.cli.available", latest, st.Reason))
	case update.StateReady:
		fmt.Println(i18n.T("update.cli.ready", latest))
		if checkOnly {
			return nil
		}
		fmt.Println(i18n.T("update.cli.applying", latest))
		return apply()
	case update.StateError:
		return fmt.Errorf("%s", st.Error)
	default:
		if !st.Supported && st.Reason != "" {
			fmt.Println(st.Reason)
		}
	}
	return nil
}
