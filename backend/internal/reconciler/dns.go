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

var safeDNSLabelRe = regexp.MustCompile(`^_?[a-z0-9]([a-z0-9_-]*[a-z0-9])?$`)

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

// efsMountTargetRecord mirrors the JSON shape stored under kind "efs_mount_target" by efsmt.
type efsMountTargetRecord struct {
	OwnerId        string   `json:"OwnerId"`
	MountTargetId  string   `json:"MountTargetId"`
	FileSystemId   string   `json:"FileSystemId"`
	SubnetId       string   `json:"SubnetId"`
	IpAddress      string   `json:"IpAddress"`
	VpcId          string   `json:"VpcId"`
	Region         string   `json:"_region"`
	SecurityGroups []string `json:"_security_groups"`
}

func efsDNSRecordsForVPC(vpcID, accountID, region string, mts []efsMountTargetRecord) []Route53Record {
	seen := map[string]bool{}
	var out []Route53Record
	for _, mt := range mts {
		if mt.VpcId != vpcID || mt.FileSystemId == "" || mt.IpAddress == "" {
			continue
		}
		if accountID != "" && mt.OwnerId != "" && mt.OwnerId != accountID {
			continue
		}
		mtReg := mt.Region
		if mtReg == "" {
			mtReg = region
		}
		if region != "" && mtReg != "" && mtReg != region {
			continue
		}
		if mtReg == "" {
			mtReg = "us-east-1"
		}
		host := fmt.Sprintf("%s.efs.%s.amazonaws.com", mt.FileSystemId, mtReg)
		key := host + "|" + mt.IpAddress
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Route53Record{
			Name:   host,
			Type:   "A",
			Values: []string{mt.IpAddress},
		})
	}
	return out
}

// buildRoute53DNSScript builds an idempotent script that writes /etc/dnsmasq.d/arena-route53.conf,
// validates it with dnsmasq --test before swapping, and restarts dnsmasq only if the config changed.
func buildRoute53DNSScript(records []Route53Record) string {
	var lines []string
	seenA := map[string]bool{}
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
					key := host + "," + addr.String()
					if seenA[key] {
						continue
					}
					seenA[key] = true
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
		case "MX":
			for _, v := range rr.Values {
				fields := strings.Fields(v)
				if len(fields) >= 2 {
					if target, ok := sanitizeDNSHost(fields[1]); ok {
						lines = append(lines, fmt.Sprintf("mx-host=%s,%s,%s", host, target, sanitizeTXTValue(fields[0])))
					}
				}
			}
		case "SRV":
			for _, v := range rr.Values {
				fields := strings.Fields(v)
				if len(fields) >= 4 {
					if target, ok := sanitizeDNSHost(fields[3]); ok {
						lines = append(lines, fmt.Sprintf("srv-host=%s,%s,%s,%s,%s", host, target, sanitizeTXTValue(fields[2]), sanitizeTXTValue(fields[0]), sanitizeTXTValue(fields[1])))
					}
				}
			}
		case "PTR":
			for _, v := range rr.Values {
				if target, ok := sanitizeDNSHost(v); ok {
					lines = append(lines, fmt.Sprintf("ptr-record=%s,%s", host, target))
				}
			}
		case "FORWARD":
			for _, v := range rr.Values {
				raw := strings.TrimSpace(v)
				ipPart, portPart, hasPort := strings.Cut(raw, "#")
				if addr, err := netip.ParseAddr(ipPart); err == nil && addr.Is4() {
					if hasPort && portPart != "" {
						lines = append(lines, fmt.Sprintf("server=/%s/%s#%s", host, addr.String(), sanitizeTXTValue(portPart)))
					} else {
						lines = append(lines, fmt.Sprintf("server=/%s/%s", host, addr.String()))
					}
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
