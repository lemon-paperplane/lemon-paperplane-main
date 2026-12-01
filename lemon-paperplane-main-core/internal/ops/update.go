package ops

import (
	"context"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/engine"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/update"
)

// UpdateLocalOps：这台电脑上的 App 自己的升级（appupdate.*）。经网关调用时由本机内核处理（不转发），
// 所以界面连着远程服务器时也能查看、应用 App 自己的更新；update.* 则是当前连接的那台服务器自己的升级。
var UpdateLocalOps = map[string]bool{"appupdate.status": true, "appupdate.check": true, "appupdate.apply": true}

// GatewayLocalOps 是网关在本机处理的全部操作。
func GatewayLocalOps() map[string]bool {
	out := map[string]bool{}
	for k := range FetchLocalOps {
		out[k] = true
	}
	for k := range UpdateLocalOps {
		out[k] = true
	}
	return out
}

func (r *Registry) updateMgr() (*update.Manager, error) {
	if r.Extras.Update == nil {
		return nil, engine.Errf("remote.unavailable")
	}
	return r.Extras.Update, nil
}

type applyIn struct {
	// Relaunch：ui = 升级后打开窗口（用户在这台电脑上点的）；background = 只在菜单栏 / 托盘（远程服务器）
	Relaunch string `json:"relaunch" enum:"ui,background"`
}

func (r *Registry) registerUpdate() {
	status := func(ctx context.Context, in *struct{}) (any, error) {
		m, err := r.updateMgr()
		if err != nil {
			return nil, err
		}
		return m.Status(), nil
	}
	check := func(ctx context.Context, in *struct{}) (any, error) {
		m, err := r.updateMgr()
		if err != nil {
			return nil, err
		}
		return m.Check(), nil
	}
	apply := func(ctx context.Context, in *applyIn) (any, error) {
		m, err := r.updateMgr()
		if err != nil {
			return nil, err
		}
		if err := m.Apply(in.Relaunch); err != nil {
			return nil, &engine.UserError{Msg: err.Error()}
		}
		return m.Status(), nil
	}
	def(r, "update.status", "Update status", "This machine's LemonPaperplane version, the latest version and the update state (idle | checking | uptodate | available | downloading | ready | applying | error).", "r", status)
	def(r, "update.check", "Check for updates", "Check for a new version now; when there is one it downloads and verifies it in the background (state becomes ready). Progress comes as update.changed events.", "", check)
	def(r, "update.apply", "Update and restart", "Install the downloaded new version and restart this machine's LemonPaperplane. Running projects on this machine are stopped. If it isn't downloaded yet it downloads first and applies when ready.", "i", apply)
	def(r, "appupdate.status", "App update status", "Like update.status, but always for the LemonPaperplane on this computer (answered locally even through a remote gateway).", "ri", status)
	def(r, "appupdate.check", "Check app updates", "Like update.check, for the LemonPaperplane on this computer.", "i", check)
	def(r, "appupdate.apply", "Update app and restart", "Like update.apply, for the LemonPaperplane on this computer.", "i", apply)
}
