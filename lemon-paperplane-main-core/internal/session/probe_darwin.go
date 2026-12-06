package session

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
)

// supported：这个系统要不要查会话。
var supported = true

// probe 跑 `launchctl managername`：成功 = 会话在；跑起来了但以非 0 退出 = 会话已结束（实测退出码 153）；
// 没跑起来或超时 = 不知道。
func probe() (model.LoginSession, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/launchctl", "managername").Output()
	if err == nil {
		return model.LoginSession{Manager: strings.TrimSpace(string(out)), Alive: true}, true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ctx.Err() == nil {
		return model.LoginSession{Alive: false}, true
	}
	return model.LoginSession{}, false
}
