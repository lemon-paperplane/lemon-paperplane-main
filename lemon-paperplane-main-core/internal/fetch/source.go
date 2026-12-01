package fetch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/engine"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/i18n"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
)

// source 是取回的来源：本机内核自己，或经访问密钥连着的一台远程服务器。
type source interface {
	spec(ctx context.Context, projectID, configID string) (*model.FetchSpec, error)
	match(ctx context.Context, projectID, configID string) (*engine.FetchMatch, error)
	open(ctx context.Context, projectID, path string) (io.ReadCloser, int64, error)
	runs(ctx context.Context) ([]model.Run, error)
	// watch 阻塞地接收运行变化，直到 ctx 结束或连接断开；connected 在连上后调用一次（补漏）
	watch(ctx context.Context, connected func(), onRun func(model.Run)) error
}

// ---------------------------------------------------------------- 本机

type localSource struct{ e *engine.Engine }

func (s *localSource) spec(_ context.Context, projectID, configID string) (*model.FetchSpec, error) {
	return s.e.FetchSpecOf(projectID, configID)
}

func (s *localSource) match(_ context.Context, projectID, configID string) (*engine.FetchMatch, error) {
	return s.e.MatchFetch(projectID, configID, nil)
}

func (s *localSource) open(_ context.Context, projectID, path string) (io.ReadCloser, int64, error) {
	f, st, err := s.e.OpenFetchFile(projectID, path)
	if err != nil {
		return nil, 0, err
	}
	return f, st.Size(), nil
}

func (s *localSource) runs(context.Context) ([]model.Run, error) { return s.e.Runs("", false), nil }

func (s *localSource) watch(ctx context.Context, connected func(), onRun func(model.Run)) error {
	ch, cancel := s.e.Bus.Subscribe()
	defer cancel()
	connected()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-ch:
			if !ok {
				return errors.New("bus closed")
			}
			if r, ok := ev.Data.(model.Run); ok && ev.Type == model.EvRun {
				onRun(r)
			}
		}
	}
}

// ---------------------------------------------------------------- 远程服务器

// errUnauthorized：访问密钥被吊销，不再重连。
var errUnauthorized = errors.New("unauthorized")

type remoteSource struct {
	base   string // https://host:port
	client *http.Client
	token  string
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *apiError) Error() string { return e.Message }

func (s *remoteSource) call(ctx context.Context, op string, in, out any) error {
	body, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, "POST", s.base+"/api/v1/call/"+op, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return errUnauthorized
	}
	var env struct {
		Result json.RawMessage `json:"result"`
		Error  *apiError       `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&env); err != nil {
		return fmt.Errorf("%s: HTTP %d", op, resp.StatusCode)
	}
	if env.Error != nil {
		// 老版本服务器没有取回相关的操作
		if env.Error.Code == "not_found" && strings.Contains(env.Error.Message, "unknown operation") {
			return errors.New(i18n.T("fetch.oldServer"))
		}
		return env.Error
	}
	if out != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

func (s *remoteSource) spec(ctx context.Context, projectID, configID string) (*model.FetchSpec, error) {
	var out *model.FetchSpec
	err := s.call(ctx, "fetch.spec", map[string]string{"projectId": projectID, "configId": configID}, &out)
	return out, err
}

func (s *remoteSource) match(ctx context.Context, projectID, configID string) (*engine.FetchMatch, error) {
	var out engine.FetchMatch
	err := s.call(ctx, "fetch.match", map[string]string{"projectId": projectID, "configId": configID}, &out)
	return &out, err
}

func (s *remoteSource) open(ctx context.Context, projectID, path string) (io.ReadCloser, int64, error) {
	q := url.Values{"projectId": {projectID}, "path": {path}}
	req, err := http.NewRequestWithContext(ctx, "GET", s.base+"/api/v1/files/raw?"+q.Encode(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, 0, errUnauthorized
		}
		var env struct {
			Error *apiError `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&env) == nil && env.Error != nil {
			return nil, 0, env.Error
		}
		return nil, 0, fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	return resp.Body, resp.ContentLength, nil
}

func (s *remoteSource) runs(ctx context.Context) ([]model.Run, error) {
	var out []model.Run
	err := s.call(ctx, "run.list", map[string]any{}, &out)
	return out, err
}

func (s *remoteSource) watch(ctx context.Context, connected func(), onRun func(model.Run)) error {
	req, err := http.NewRequestWithContext(ctx, "GET", s.base+"/api/v1/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return errUnauthorized
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("events: HTTP %d", resp.StatusCode)
	}
	connected()
	br := bufio.NewReaderSize(resp.Body, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if bytes.HasPrefix(line, []byte("data: ")) {
			var ev struct {
				Type string          `json:"type"`
				Data json.RawMessage `json:"data"`
			}
			if json.Unmarshal(bytes.TrimSpace(line[6:]), &ev) == nil && ev.Type == model.EvRun {
				var r model.Run
				if json.Unmarshal(ev.Data, &r) == nil {
					onRun(r)
				}
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
}
