package netcfg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"tunnelkit/fortivpn"
)

const (
	linuxDNSBackendResolvectl = "resolvectl"
	linuxDNSBackendResolvconf = "resolvconf"
)

func applyLinuxDNS(ctx context.Context, run cmdRunner, iface string, plan DNSPlan, journal *Journal) (string, error) {
	return applyLinuxDNSWithOptions(ctx, run, iface, plan, journal, true)
}

func applyLinuxDNSWithOptions(ctx context.Context, run cmdRunner, iface string, plan DNSPlan, journal *Journal, warnSplitFallback bool) (string, error) {
	if !HasEffectiveDNS(plan) {
		return "", nil
	}

	var servers []string
	for _, s := range plan.Servers {
		if s.IsValid() && !s.IsUnspecified() {
			servers = append(servers, s.String())
		}
	}

	// 1. Prefer systemd-resolved via resolvectl (per-link DNS + routing domains).
	// Follow systemd-resolved's RESOLVED-VPNS.md ordering: disable per-link DoT/DNSSEC
	// best-effort, then configure routing/search domains and default-route BEFORE
	// setting DNS servers to avoid transient DNS leaks or strict DoT/DNSSEC failures.
	entry := JournalEntry{
		Kind:  KindLinuxDNS,
		Iface: iface,
		Key:   linuxDNSBackendResolvectl,
	}
	// Probe without mutation: installed resolvectl may have no running resolver service.
	if _, probeErr := run(ctx, "", "resolvectl", "status", iface); probeErr == nil {
		if err := journal.Record(entry); err != nil {
			return "", err
		}
		var (
			domainArgs      []string
			defaultRouteVal string
		)
		switch plan.Mode {
		case fortivpn.DNSSplit:
			domainArgs = []string{"domain", iface}
			for _, d := range plan.Domains {
				trimmed := strings.Trim(strings.TrimSpace(d), ".")
				if trimmed != "" {
					domainArgs = append(domainArgs, "~"+trimmed)
				}
			}
			defaultRouteVal = "false"
		case fortivpn.DNSFull:
			domainArgs = []string{"domain", iface, "~."}
			for _, d := range plan.Domains {
				trimmed := strings.Trim(strings.TrimSpace(d), ".")
				if trimmed != "" {
					domainArgs = append(domainArgs, trimmed)
				}
			}
			defaultRouteVal = "true"
		}

		// Best-effort: global DNSOverTLS=yes or DNSSEC=yes can break unsigned port-53
		// corporate resolvers. Older systemd builds without these subcommands are
		// tolerated; `resolvectl revert` restores link defaults on disconnect.
		_, _ = run(ctx, "", "resolvectl", "dnsovertls", iface, "no")
		_, _ = run(ctx, "", "resolvectl", "dnssec", iface, "no")

		if len(domainArgs) > 2 {
			if _, err := run(ctx, "", "resolvectl", domainArgs...); err != nil {
				return "", fmt.Errorf("resolvectl domain %s: %w", iface, err)
			}
		}
		if defaultRouteVal != "" {
			if _, err := run(ctx, "", "resolvectl", "default-route", iface, defaultRouteVal); err != nil {
				return "", fmt.Errorf("resolvectl default-route %s %s: %w", iface, defaultRouteVal, err)
			}
		}
		dnsArgs := append([]string{"dns", iface}, servers...)
		if _, err := run(ctx, "", "resolvectl", dnsArgs...); err != nil {
			return "", fmt.Errorf("resolvectl dns %s: %w", iface, err)
		}
		_, _ = run(ctx, "", "resolvectl", "flush-caches")
		return linuxDNSBackendResolvectl, nil
	}

	// 2. Fallback to openresolv / resolvconf if systemd-resolved is unavailable.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rcEntry := JournalEntry{
		Kind:  KindLinuxDNS,
		Iface: iface,
		Key:   linuxDNSBackendResolvconf,
	}
	if err := journal.Record(rcEntry); err != nil {
		return "", err
	}

	var sb strings.Builder
	for _, s := range servers {
		sb.WriteString("nameserver ")
		sb.WriteString(s)
		sb.WriteByte('\n')
	}
	if len(plan.Domains) > 0 {
		sb.WriteString("search ")
		sb.WriteString(strings.Join(plan.Domains, " "))
		sb.WriteByte('\n')
	}
	if _, err := run(ctx, sb.String(), "resolvconf", "-a", iface+".tunnelkit"); err != nil {
		if commandDidNotStart(err) {
			err = errors.Join(err, journal.Remove(rcEntry))
		}
		return "", fmt.Errorf("linux DNS configuration failed (neither resolvectl nor resolvconf succeeded): %w", err)
	}
	if warnSplitFallback && plan.Mode == fortivpn.DNSSplit {
		loggerFromContext(ctx).Warn("systemd-resolved unavailable; fell back to resolvconf, which cannot guarantee split-DNS per-domain routing",
			"iface", iface, "domains", plan.Domains)
	}
	return linuxDNSBackendResolvconf, nil
}

func removeLinuxDNS(ctx context.Context, run cmdRunner, iface string, backend string) error {
	if iface == "" {
		return nil
	}
	switch backend {
	case linuxDNSBackendResolvconf:
		out, err := run(ctx, "", "resolvconf", "-d", iface+".tunnelkit")
		if err != nil && !isRouteNotInTable(out, err) && !isIgnorableLinuxDNSError(out, err) {
			return err
		}
		return nil
	default:
		out, err := run(ctx, "", "resolvectl", "revert", iface)
		if err != nil {
			if isIgnorableLinuxDNSError(out, err) {
				return nil
			}
			return err
		}
		_, _ = run(ctx, "", "resolvectl", "flush-caches")
		return nil
	}
}

// ensureLinuxDNS verifies that systemd-resolved / resolvconf settings survive
// sleep/wake or NetworkManager link transitions and restores them if cleared,
// keeping the recovery journal synchronized if the active DNS backend changes.
func ensureLinuxDNS(ctx context.Context, run cmdRunner, iface string, backend string, plan DNSPlan, journal *Journal) (string, error) {
	if !HasEffectiveDNS(plan) || iface == "" {
		return "", nil
	}
	switch backend {
	case linuxDNSBackendResolvconf:
		return applyLinuxDNSWithOptions(ctx, run, iface, plan, journal, false)
	default:
		out, err := run(ctx, "", "resolvectl", "status", iface)
		if err == nil && linuxResolvectlMatches(out, plan) {
			return backend, nil
		}
		return applyLinuxDNSWithOptions(ctx, run, iface, plan, journal, true)
	}
}

func linuxResolvectlMatches(out string, plan DNSPlan) bool {
	for _, s := range plan.Servers {
		if s.IsValid() && !s.IsUnspecified() && !strings.Contains(out, s.String()) {
			return false
		}
	}
	switch plan.Mode {
	case fortivpn.DNSFull:
		return strings.Contains(out, "~.")
	case fortivpn.DNSSplit:
		for _, d := range plan.Domains {
			trimmed := strings.Trim(strings.TrimSpace(d), ".")
			if trimmed != "" && !strings.Contains(out, "~"+trimmed) {
				return false
			}
		}
	}
	return true
}

func isIgnorableLinuxDNSError(out string, err error) bool {
	if err == nil {
		return true
	}
	lower := strings.ToLower(out + " " + err.Error())
	return strings.Contains(lower, "unknown interface") ||
		strings.Contains(lower, "no such device") ||
		strings.Contains(lower, "cannot find device")
}

// A failed invocation may already have changed DNS; only a launch failure proves otherwise.
func commandDidNotStart(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist)
}
