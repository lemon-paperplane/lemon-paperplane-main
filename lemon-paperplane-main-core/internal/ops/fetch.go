package ops

import (
	"context"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/engine"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/fetch"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/gateway"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/i18n"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
)

// FetchLocalOps 是「这台电脑上」的取回操作：经网关调用时由本机内核自己处理（不转发给服务器），远程调用一律拒绝。
var FetchLocalOps = map[string]bool{
	"fetch.target": true, "fetch.setTarget": true, "fetch.start": true, "fetch.jobs": true, "fetch.cancel": true,
}

// fetchClientOnly：只在本机接口上调的（带访问密钥 / 列出本机设置）。
var fetchClientOnly = map[string]bool{"fetch.servers": true, "fetch.watch": true}

func (r *Registry) fetchMgr() (*fetch.Manager, error) {
	if r.Extras.Fetch == nil {
		return nil, engine.Errf("remote.unavailable")
	}
	return r.Extras.Fetch, nil
}

// fetchServer：经网关调用时是那台服务器，否则是本机。
func (r *Registry) fetchServer(ctx context.Context) (*fetch.Manager, string, error) {
	m, err := r.fetchMgr()
	if err != nil {
		return nil, "", err
	}
	if c := gateway.ConnFrom(ctx); c != nil {
		if c.ServerKey() == "" {
			return nil, "", &engine.UserError{Msg: i18n.T("fetch.serverGone")}
		}
		return m, c.ServerKey(), nil
	}
	return m, m.LocalID(), nil
}

func (r *Registry) registerFetch() {
	// ---------------------------------------------------------------- 服务器这一侧（存在运行配置上，经网关转发给服务器）
	def(r, "fetch.spec", "Get fetch rules", "Which files to fetch back after a run configuration finishes, and when (success | always | manual). Null when not set. The folder on the client is set per client with fetch.setTarget.", "r",
		func(ctx context.Context, in *struct {
			ProjectID string `json:"projectId" required:"true"`
			ConfigID  string `json:"configId" required:"true"`
		}) (any, error) {
			return r.e.FetchSpecOf(in.ProjectID, in.ConfigID)
		})

	def(r, "fetch.setSpec", "Set fetch rules", "Set which files to fetch back after a run configuration finishes. Each rule path is relative to the project root (or absolute) and may use * ? [..] and ** (any folders); a rule starting with ! excludes (without / it matches file names, e.g. !*.pdb). A path without wildcards fetches that file or the whole folder. into = sub-folder inside the fetch folder. when: success (default, exit code 0) | always | manual. Empty rules remove the setting.", "",
		func(ctx context.Context, in *struct {
			ProjectID string            `json:"projectId" required:"true"`
			ConfigID  string            `json:"configId" required:"true"`
			Rules     []model.FetchRule `json:"rules"`
			When      string            `json:"when" enum:"success,always,manual"`
		}) (any, error) {
			return r.e.SetFetchSpec(in.ProjectID, in.ConfigID, in.Rules, in.When)
		})

	def(r, "fetch.match", "Preview fetch", "List the files the fetch rules match right now: path (for download), dest (place inside the fetch folder), size, modTime; plus total bytes and rules that matched nothing. Pass rules to preview unsaved rules.", "r",
		func(ctx context.Context, in *struct {
			ProjectID string            `json:"projectId" required:"true"`
			ConfigID  string            `json:"configId"`
			Rules     []model.FetchRule `json:"rules"`
		}) (any, error) {
			return r.e.MatchFetch(in.ProjectID, in.ConfigID, in.Rules)
		})

	// ---------------------------------------------------------------- 这台电脑这一侧（本机内核执行）
	def(r, "fetch.target", "Get local fetch folder", "The folder on this computer that a run configuration's files are fetched into (each fetch creates a new sub-folder <name>_<date-time>), and how many fetches to keep. Null when not set.", "r",
		func(ctx context.Context, in *struct {
			ProjectID string `json:"projectId" required:"true"`
			ConfigID  string `json:"configId" required:"true"`
		}) (any, error) {
			m, server, err := r.fetchServer(ctx)
			if err != nil {
				return nil, err
			}
			return m.GetTarget(server, in.ProjectID, in.ConfigID), nil
		})

	def(r, "fetch.setTarget", "Set local fetch folder", "Set the folder on this computer to fetch a run configuration's files into (absolute path; empty removes) and keep (0 = keep every fetch, otherwise older fetch folders move to the trash). configName names the new folders.", "",
		func(ctx context.Context, in *struct {
			ProjectID  string `json:"projectId" required:"true"`
			ConfigID   string `json:"configId" required:"true"`
			Dir        string `json:"dir"`
			Keep       int    `json:"keep"`
			ConfigName string `json:"configName"`
		}) (any, error) {
			m, server, err := r.fetchServer(ctx)
			if err != nil {
				return nil, err
			}
			name := in.ConfigName
			if name == "" && server == m.LocalID() {
				if p, ok := r.e.Store.Project(in.ProjectID); ok {
					for _, mod := range p.Modules {
						for _, c := range mod.RunConfigs {
							if c.ID == in.ConfigID {
								name = c.Name
							}
						}
					}
				}
			}
			return m.SetTarget(server, in.ProjectID, in.ConfigID, name, in.Dir, in.Keep)
		})

	def(r, "fetch.start", "Fetch now", "Fetch the files matched by a run configuration's fetch rules into a new folder on this computer now (needs fetch.setTarget). Returns the fetch job; progress comes as fetch.changed events.", "",
		func(ctx context.Context, in *struct {
			ProjectID  string `json:"projectId" required:"true"`
			ConfigID   string `json:"configId" required:"true"`
			ConfigName string `json:"configName"`
			RunID      string `json:"runId"`
		}) (any, error) {
			m, server, err := r.fetchServer(ctx)
			if err != nil {
				return nil, err
			}
			return m.Start(server, in.ProjectID, in.ConfigID, in.ConfigName, in.RunID, "manual")
		})

	def(r, "fetch.jobs", "List fetches", "Fetches into this computer from the current server: running ones first, then history (newest first).", "r",
		func(ctx context.Context, in *struct {
			ProjectID string `json:"projectId"`
			ConfigID  string `json:"configId"`
			Active    bool   `json:"active"`
			Limit     int    `json:"limit"`
		}) (any, error) {
			m, server, err := r.fetchServer(ctx)
			if err != nil {
				return nil, err
			}
			return m.Jobs(server, in.ProjectID, in.ConfigID, in.Active, in.Limit), nil
		})

	def(r, "fetch.cancel", "Cancel fetch", "Cancel a running fetch (the partly downloaded folder is removed).", "",
		func(ctx context.Context, in *struct {
			ID string `json:"id" required:"true"`
		}) (any, error) {
			m, err := r.fetchMgr()
			if err != nil {
				return nil, err
			}
			return nil, m.Cancel(in.ID)
		})

	def(r, "fetch.servers", "Servers with fetch", "Remote servers that have fetch folders on this computer (url + fingerprint, no keys), so the app can hand them to fetch.watch on start.", "ri",
		func(ctx context.Context, in *struct{}) (any, error) {
			m, err := r.fetchMgr()
			if err != nil {
				return nil, err
			}
			out := m.Servers()
			if out == nil {
				out = []fetch.Server{}
			}
			return out, nil
		})

	def(r, "fetch.watch", "Watch server for fetch", "Keep watching a remote server's runs (access key kept in memory only) so files are fetched after its runs finish even when the app shows another server.", "i",
		func(ctx context.Context, in *struct {
			URL         string `json:"url" required:"true"`
			Fingerprint string `json:"fingerprint"`
			Trusted     bool   `json:"trusted"`
			Token       string `json:"token" required:"true"`
		}) (any, error) {
			g, err := r.gatewayMgr()
			if err != nil {
				return nil, err
			}
			id, err := g.Watch(ctx, in.URL, in.Fingerprint, in.Token, in.Trusted)
			if err != nil {
				return nil, err
			}
			return map[string]string{"serverId": id}, nil
		})
}
