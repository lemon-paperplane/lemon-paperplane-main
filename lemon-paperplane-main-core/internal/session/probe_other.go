//go:build !darwin

package session

import "github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"

// 只有 macOS 有「注销后进程还活着、却连不上系统服务」的问题。
var supported = false

func probe() (model.LoginSession, bool) { return model.LoginSession{}, false }
