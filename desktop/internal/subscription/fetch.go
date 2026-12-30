package subscription

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

const (
	Timeout = 45 * time.Second
	// Subscriptions are category lists, not backups; 16 MiB comfortably covers
	// every published domain list while keeping a hostile endpoint from pinning
	// memory with an endless body.
	ruleSetMaxBodyBytes = routing.MaxSubscriptionBytes
	ruleSetMaxRedirects = 3
)

type Result struct {
	Body         []byte
	NotModified  bool
	ETag         string
	LastModified string
}

// fetchRuleSet downloads the subscription over HTTPS, through the user's proxy
// when one is configured because the common list hosts are unreachable from
// some networks without it. A direct attempt's dial guard rejects every
// non-public address, so a stored URL cannot be repointed at localhost or the
// LAN, and redirects cannot smuggle the request there either: every hop goes
// through the same guarded transport and must stay on HTTPS.
func Fetch(ctx context.Context, set routing.RuleSet) (Result, error) {
	if err := routing.ValidateSourceURL(set.URL); err != nil {
		return Result{}, err
	}
	target, err := url.Parse(set.URL)
	if err != nil {
		return Result{}, fmt.Errorf("订阅地址无法解析：%w", err)
	}
	return fetchRuleSetWithFallback(ctx, set, detectRuleSetProxy(target), func(ctx context.Context, set routing.RuleSet, proxy *url.URL) (Result, error) {
		return fetchRuleSetOnce(ctx, set, ruleSetTransport(proxy))
	})
}

func ruleSetTransport(proxy *url.URL) *http.Transport {
	transport := &http.Transport{
		TLSHandshakeTimeout:   15 * time.Second,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     true,
		ResponseHeaderTimeout: 20 * time.Second,
	}
	if proxy == nil {
		dialer := &net.Dialer{
			Timeout: 15 * time.Second,
			Control: guardRuleSetDialAddress,
		}
		transport.DialContext = dialer.DialContext
		return transport
	}
	// This transport only ever dials the proxy, which is usually on loopback and
	// so cannot pass the dial guard. Targets are checked per hop in Proxy instead.
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	transport.DialContext = dialer.DialContext
	transport.Proxy = func(request *http.Request) (*url.URL, error) {
		if err := guardRuleSetProxyTarget(request.URL.Hostname()); err != nil {
			return nil, err
		}
		return proxy, nil
	}
	return transport
}

func fetchRuleSetOnce(ctx context.Context, set routing.RuleSet, transport *http.Transport) (Result, error) {
	client := &http.Client{
		Transport: transport,
		Timeout:   Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return errors.New("订阅地址重定向到了非 HTTPS 地址")
			}
			if len(via) > ruleSetMaxRedirects {
				return errors.New("订阅地址重定向次数过多")
			}
			return nil
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, set.URL, nil)
	if err != nil {
		return Result{}, fmt.Errorf("订阅地址无法构造请求：%w", err)
	}
	request.Header.Set("User-Agent", "HypoMux")
	request.Header.Set("Accept", "application/json, text/yaml, text/plain")
	if set.ETag != "" {
		request.Header.Set("If-None-Match", set.ETag)
	}
	if set.LastModified != "" {
		request.Header.Set("If-Modified-Since", set.LastModified)
	}
	response, err := client.Do(request)
	if err != nil {
		return Result{}, &ruleSetConnectError{err: fmt.Errorf("下载订阅内容失败：%w", err)}
	}
	defer response.Body.Close()
	result := Result{
		ETag:         response.Header.Get("ETag"),
		LastModified: response.Header.Get("Last-Modified"),
	}
	if response.StatusCode == http.StatusNotModified {
		result.NotModified = true
		return result, nil
	}
	if response.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("订阅服务器返回状态码 %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, ruleSetMaxBodyBytes+1))
	if err != nil {
		return Result{}, fmt.Errorf("读取订阅内容失败：%w", err)
	}
	if len(body) > ruleSetMaxBodyBytes {
		return Result{}, errors.New("订阅内容超过 16 MiB 上限")
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return Result{}, errors.New("订阅内容为空")
	}
	result.Body = body
	return result, nil
}

// guardRuleSetDialAddress runs after DNS resolution, which is the only point
// where a rebinding or pinned-host response can still be stopped.
func guardRuleSetDialAddress(network, address string, _ syscall.RawConn) error {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return fmt.Errorf("订阅下载不允许的网络类型：%s", network)
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("订阅下载收到无效地址：%s", address)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("订阅地址解析到了无效地址：%s", host)
	}
	if isNonPublicRuleSetIP(ip) {
		return fmt.Errorf("订阅地址解析到了不允许的内网地址：%s", host)
	}
	return nil
}

func isNonPublicRuleSetIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified()
}
