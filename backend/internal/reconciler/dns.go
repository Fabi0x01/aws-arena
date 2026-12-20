package reconciler

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

// Route53Record is a resolved private hosted zone record pushed into dnsmasq on vpc-router.
type Route53Record struct {
	Name   string
	Type   string
	Values []string
}

var safeDNSLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9_-]*[a-z0-9])?$`)

func sanitizeDNSHost(raw string) (string, bool) {
	h := strings.TrimSuffix(strings.TrimSpace(strings.ToLower(raw)), ".")
	if h == "" || len(h) > 253 {
		return "", false
	}
	for _, lbl := range strings.Split(h, ".") {
		if len(lbl) == 0 || len(lbl) > 63 || !safeDNSLabelRe.MatchString(lbl) {
			return "", false
		}
	}
	return h, true
}

func sanitizeTXTValue(raw string) string {
	var b strings.Builder
	for _, r := range strings.Trim(raw, `"`) {
		if r < 32 || r > 126 || r == '"' || r == '\\' || r == '$' || r == '`' || r == '\r' || r == '\n' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// buildRoute53DNSScript builds an idempotent script that writes /etc/dnsmasq.d/arena-route53.conf,
// validates it with dnsmasq --test before swapping, and restarts dnsmasq only if the config changed.
func buildRoute53DNSScript(records []Route53Record) string {
	var lines []string
	seenCNAME := map[string]bool{}
	for _, rr := range records {
		host, ok := sanitizeDNSHost(rr.Name)
		if !ok {
			continue
		}
		switch strings.ToUpper(rr.Type) {
		case "A":
			for _, v := range rr.Values {
				if addr, err := netip.ParseAddr(strings.TrimSpace(v)); err == nil && addr.Is4() {
					lines = append(lines, fmt.Sprintf("host-record=%s,%s", host, addr.String()))
				}
			}
		case "AAAA":
			for _, v := range rr.Values {
				if addr, err := netip.ParseAddr(strings.TrimSpace(v)); err == nil && addr.Is6() && addr.Zone() == "" {
					lines = append(lines, fmt.Sprintf("host-record=%s,%s", host, addr.String()))
				}
			}
		case "CNAME":
			if len(rr.Values) > 0 {
				if target, ok := sanitizeDNSHost(rr.Values[0]); ok && target != host && !seenCNAME[host] {
					seenCNAME[host] = true
					lines = append(lines, fmt.Sprintf("cname=%s,%s", host, target))
				}
			}
		case "TXT":
			for _, v := range rr.Values {
				clean := sanitizeTXTValue(v)
				if clean != "" {
					lines = append(lines, fmt.Sprintf("txt-record=%s,\"%s\"", host, clean))
				}
			}
		}
	}

	conf := strings.Join(lines, "\n")
	if conf != "" {
		conf += "\n"
	}
	return fmt.Sprintf(`mkdir -p /etc/dnsmasq.d
cat > /etc/dnsmasq.d/arena-route53.conf.new <<'ARENA_R53_EOF'
%sARENA_R53_EOF
touch /etc/dnsmasq.d/arena-route53.conf
if ! cmp -s /etc/dnsmasq.d/arena-route53.conf.new /etc/dnsmasq.d/arena-route53.conf; then
  TMPDIR=$(mktemp -d)
  cp /etc/dnsmasq.d/*.conf "$TMPDIR/" 2>/dev/null || true
  cp /etc/dnsmasq.d/arena-route53.conf.new "$TMPDIR/arena-route53.conf"
  if dnsmasq --test --conf-dir="$TMPDIR" >>/var/log/dnsmasq.log 2>&1; then
    rm -rf "$TMPDIR"
    mv /etc/dnsmasq.d/arena-route53.conf.new /etc/dnsmasq.d/arena-route53.conf
    pkill -x dnsmasq 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      pgrep -x dnsmasq >/dev/null 2>&1 || break
      sleep 0.05
    done
    setsid dnsmasq --conf-dir=/etc/dnsmasq.d --no-daemon --log-facility=/var/log/dnsmasq.log </dev/null >>/var/log/dnsmasq.log 2>&1 &
  else
    rm -rf "$TMPDIR" /etc/dnsmasq.d/arena-route53.conf.new
  fi
else
  rm -f /etc/dnsmasq.d/arena-route53.conf.new
fi
`, conf)
}
