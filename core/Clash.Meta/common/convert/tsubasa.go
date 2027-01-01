package convert

// tsubasa:// share-link conversion.
//
// Official format (AFK-in-RL/tsubasa subscribe package):
//
//	tsubasa://PASSWORD@server:15300?obfs=tls&ip=10.9.0.0/24#name
//
// The password is percent-encoded userinfo, the fragment is the node name,
// and a subscription body is a (usually base64-wrapped) list of such links.
// Panels (slugger and friends) may add extra parameters; unknown ones are
// ignored, never an error.
//
// Mapping notes, where the link format and this core's YAML outbound differ:
//   - obfs=none in a link means obfuscation OFF (official semantics), while
//     YAML `obfs: none` in the outbound means on with a random prefix. The
//     converter therefore omits obfs for none/absent instead of copying it.
//   - ip= is the client's address inside a TUN tunnel. This outbound is
//     streams/datagrams only (no TUN packet forwarding), so ip is accepted
//     and ignored rather than applied somewhere it would be wrong.
//   - via= (relay chain) has no outbound equivalent yet; silently dropping
//     it would dial a different path than the link describes, so those
//     links are rejected with a reason instead.
//   - also= (extra ways) maps to the outbound also list: comma-separated
//     IP literals, each optionally IP:PORT; hostnames are rejected, as
//     official also= requires.
//   - transport=faketcp / faketcp-auto likewise: the outbound only speaks
//     UDP (fake-TCP sockets bypass Android VpnService.protect and would
//     loop into the tunnel), so those links are rejected with a reason.
//   - A missing port defaults to 15300, the official server port.

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

const tsubasaDefaultPort = 15300

// ParseTsubasaLink converts one tsubasa:// share-link into a proxy mapping
// for the tsubasa outbound. It is exported so the paste-import path can
// surface the rejection reason; subscription conversion skips bad lines.
func ParseTsubasaLink(link string) (map[string]any, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return nil, fmt.Errorf("tsubasa 链接解析失败: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "tsubasa") {
		return nil, fmt.Errorf("不是 tsubasa:// 链接（scheme=%q）", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("tsubasa 链接缺少服务器地址")
	}
	port := tsubasaDefaultPort
	if raw := u.Port(); raw != "" {
		port, err = strconv.Atoi(raw)
		if err != nil || port <= 0 || port > 0xFFFF {
			return nil, fmt.Errorf("tsubasa 链接端口 %q 不合法（1-65535）", raw)
		}
	}
	password := ""
	if u.User != nil {
		// Username()/Password() return the percent-decoded userinfo.
		password = u.User.Username()
		if suffix, ok := u.User.Password(); ok {
			password += ":" + suffix
		}
	}
	if password == "" {
		return nil, fmt.Errorf("tsubasa 链接缺少密码（格式 tsubasa://密码@服务器:端口#名称）")
	}

	// Query keys are matched case-insensitively; first value wins.
	query := map[string]string{}
	for key, values := range u.Query() {
		lower := strings.ToLower(key)
		if _, seen := query[lower]; !seen && len(values) > 0 {
			query[lower] = values[0]
		}
	}
	get := func(keys ...string) string {
		for _, key := range keys {
			if value, ok := query[key]; ok {
				return value
			}
		}
		return ""
	}

	if get("via") != "" {
		return nil, fmt.Errorf("tsubasa 链接带 via 中继链，本客户端暂不支持链式中继")
	}

	switch transport := strings.ToLower(get("transport")); transport {
	case "", "udp", "tcp": // tcp is the pre-312 name for the same UDP server
	case "faketcp", "faketcp-auto":
		return nil, fmt.Errorf("tsubasa 链接 transport=%s 不支持（本客户端只走 UDP，faketcp 套接字不走 Android protect 会回环）", transport)
	default:
		return nil, fmt.Errorf("tsubasa 链接 transport %q 不合法", transport)
	}

	name := strings.TrimSpace(u.Fragment)
	if name == "" {
		name = net.JoinHostPort(host, strconv.Itoa(port))
	}

	proxy := map[string]any{
		"name":     name,
		"type":     "tsubasa",
		"server":   host,
		"port":     port,
		"password": password,
		"udp":      true,
		"paths":    4,
		"fec":      true,
		"harq":     true,
		"streams":  true,
	}

	look := strings.ToLower(get("look"))
	lookName := get("sni", "look-name", "look_name")
	if look == "tls" {
		// The TLS look belongs to fake-TCP; over UDP the same intent is the
		// QUIC look (official links rewritten from tcp transport do this).
		look = "quic"
	}
	switch look {
	case "":
	case "quic":
		if lookName == "" {
			return nil, fmt.Errorf("tsubasa 链接 look=quic 需要 sni 参数（要模仿的站点名）")
		}
		proxy["look"] = "quic"
		proxy["look-name"] = lookName
	default:
		return nil, fmt.Errorf("tsubasa 链接 look %q 不合法，可用 quic", look)
	}

	switch obfs := strings.ToLower(get("obfs")); obfs {
	case "", "none", "off", "false", "no", "0":
		// Official link semantics: no obfuscation. Omit the key entirely;
		// YAML obfs:none would mean on-with-random-prefix in this core.
	case "tls":
		if look != "" {
			return nil, fmt.Errorf("tsubasa 链接 look 与 obfs 不能同时开，二选一")
		}
		proxy["obfs"] = "tls"
	case "true", "on", "yes", "1", "plain", "random":
		if look != "" {
			return nil, fmt.Errorf("tsubasa 链接 look 与 obfs 不能同时开，二选一")
		}
		proxy["obfs"] = true
	default:
		return nil, fmt.Errorf("tsubasa 链接 obfs %q 不合法，可用 tls/none", obfs)
	}
	if prefix := strings.ToLower(get("obfs-prefix", "obfs_prefix")); prefix == "tls" || prefix == "none" {
		proxy["obfs-prefix"] = prefix
	}

	// Optional tuning parameters panels may add. Bad values are ignored
	// (the outbound defaults apply) rather than failing the whole import.
	boolParam := func(key string) {
		if raw, ok := query[key]; ok {
			if value, err := strconv.ParseBool(strings.TrimSpace(raw)); err == nil {
				proxy[key] = value
			}
		}
	}
	boolParam("fec")
	boolParam("harq")
	boolParam("streams")
	boolParam("udp")
	if raw, ok := query["paths"]; ok {
		if value, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && value >= 1 && value <= 16 {
			proxy["paths"] = value
		}
	}
	if raw, ok := query["mtu"]; ok {
		if value, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && value > 0 && value <= 65535 {
			proxy["mtu"] = value
		}
	}
	if raw := get("window"); raw != "" {
		proxy["window"] = raw
	}
	if raw := get("policy"); raw != "" {
		proxy["policy"] = raw
	}
	if raw := get("also"); raw != "" {
		var also []string
		for _, entry := range strings.Split(raw, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			if err := validateTsubasaAlso(entry); err != nil {
				return nil, err
			}
			also = append(also, entry)
		}
		if len(also) > 0 {
			proxy["also"] = also
		}
	}
	// ip= intentionally not mapped: TUN client address, streams mode has
	// no TUN interface to assign it to. Unknown parameters are ignored.
	return proxy, nil
}

// validateTsubasaAlso checks one also= entry: IP literal, optionally
// IP:PORT ([IPv6]:PORT). Hostnames are not accepted.
func validateTsubasaAlso(entry string) error {
	if net.ParseIP(entry) != nil {
		return nil
	}
	host, portStr, err := net.SplitHostPort(entry)
	if err != nil || net.ParseIP(host) == nil {
		return fmt.Errorf("tsubasa 链接 also %q 不合法：want IP addresses, or IP:PORT, by commas（不接受域名）", entry)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 0xFFFF {
		return fmt.Errorf("tsubasa 链接 also %q 端口不合法（1-65535）", entry)
	}
	return nil
}
