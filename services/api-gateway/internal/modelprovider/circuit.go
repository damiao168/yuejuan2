// Package modelprovider 管理本进程的外部模型生成熔断状态。
package modelprovider

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	failureThreshold = 3
	cooldown         = 30 * time.Second
	stateRetention   = 5 * time.Minute
	maxKeys          = 1024
)

const (
	CircuitOpenCode    = "model_provider_circuit_open"
	CircuitOpenMessage = "模型服务暂时不可用，请稍后重试。"
)

var ErrCircuitOpen = errors.New(CircuitOpenCode)

var GenerationCircuit = newCircuit(time.Now, maxKeys)

// Key 只包含配置的供应商、端点和模型，探测和生成共享状态，凭据轮换也不重置该状态。
type Key [sha256.Size]byte

func NewKey(provider, baseURL, model string) Key {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint, err := url.Parse(baseURL); err == nil && endpoint.Host != "" {
		host := strings.ToLower(endpoint.Hostname())
		port := endpoint.Port()
		switch {
		case port != "" && !(endpoint.Scheme == "https" && port == "443"):
			endpoint.Host = net.JoinHostPort(host, port)
		case strings.Contains(host, ":"):
			endpoint.Host = "[" + host + "]"
		default:
			endpoint.Host = host
		}
		baseURL = endpoint.String()
	}
	return sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(provider)) + "\x00" + baseURL + "\x00" + strings.TrimSpace(model)))
}

type state struct {
	failures   int
	generation uint64
	inFlight   int
	probe      bool
	openUntil  time.Time
	updated    time.Time
}

type Circuit struct {
	mu     sync.Mutex
	now    func() time.Time
	limit  int
	states map[Key]*state
	stats  Stats
}

// Stats 按进程汇总，不暴露模型名称、地址或凭据。Open 计入冷却中的状态和进行中的恢复试探。
type Stats struct {
	Open, Opened, Rejected, Untracked uint64
}

func newCircuit(now func() time.Time, limit int) *Circuit {
	return &Circuit{now: now, limit: limit, states: make(map[Key]*state)}
}

func (c *Circuit) Snapshot() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := c.stats
	now := c.now()
	for _, entry := range c.states {
		if entry.probe || now.Before(entry.openUntil) {
			result.Open++
		}
	}
	return result
}

// CheckOpen 让付费探测在模型列表查询前也能快速退出。真正的半开资格仍由发送生成请求时领取。
func (c *Circuit) CheckOpen(ctx context.Context, key Key) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.checkOpenLocked(c.states[key], c.now())
}

func (c *Circuit) checkOpenLocked(entry *state, now time.Time) error {
	if entry != nil && (entry.probe || now.Before(entry.openUntil)) {
		c.stats.Rejected++
		return ErrCircuitOpen
	}
	return nil
}

func (c *Circuit) admit(key Key) (entry *state, generation uint64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	entry = c.states[key]
	if err := c.checkOpenLocked(entry, now); err != nil {
		return nil, 0, err
	}
	if entry == nil || (entry.openUntil.IsZero() && entry.inFlight == 0 && now.Sub(entry.updated) >= stateRetention) {
		if len(c.states) >= c.limit {
			// 同一端点恢复时仍要半开；只在需要新槽位时淘汰长期无调用的状态。
			for other, existing := range c.states {
				if existing.inFlight == 0 && now.Sub(existing.updated) >= stateRetention {
					delete(c.states, other)
				}
			}
		}
		// 配置数超出上限时，未知模型仍可请求；不挤掉其它模型正在使用的熔断状态。
		if len(c.states) >= c.limit {
			c.stats.Untracked++
			return nil, 0, nil
		}
		entry = &state{}
		c.states[key] = entry
	}
	entry.inFlight++
	entry.probe = !entry.openUntil.IsZero()
	return entry, entry.generation, nil
}

func (c *Circuit) complete(key Key, entry *state, generation uint64, status int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.inFlight--
	// 打开前已在途的返回值可能迟到，不能改写新一轮冷却或半开结果。
	if entry.generation == generation {
		now := c.now()
		entry.updated = now
		switch {
		case status == http.StatusTooManyRequests || status >= 500 && status < 600:
			entry.failures++
			if entry.probe || entry.failures >= failureThreshold {
				entry.generation++
				entry.openUntil = now.Add(cooldown)
				c.stats.Opened++
			}
		case status >= 200 && status < 300:
			entry.failures = 0
			entry.openUntil = time.Time{}
		}
		// 取消、无响应及其它状态既不打开熔断器，也不作为已恢复的证据。
		entry.probe = false
	}
	if entry.inFlight == 0 && entry.failures == 0 {
		delete(c.states, key)
	}
}

// Do 在实际生成前领取资格。HTTP 状态返回后即可判定健康度，长流式正文不会占用半开资格。
func (c *Circuit) Do(client *http.Client, req *http.Request, key Key) (*http.Response, error) {
	return c.DoWithAdmission(client, req, key, nil)
}

// DoWithAdmission 在取得熔断资格后、发送 HTTP 前执行可选的调用方准入。
// 本地准入失败释放半开资格，供应商失败次数与冷却时间不变。
func (c *Circuit) DoWithAdmission(client *http.Client, req *http.Request, key Key, admit func(context.Context) error) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	entry, generation, err := c.admit(key)
	if err != nil {
		return nil, err
	}
	status := 0
	if entry != nil {
		defer func() { c.complete(key, entry, generation, status) }()
	}
	if admit != nil {
		if err := admit(req.Context()); err != nil {
			return nil, err
		}
	}
	response, err := client.Do(req)
	if err == nil && req.Context().Err() == nil {
		status = response.StatusCode
	}
	return response, err
}
