package alerts

import (
	"fmt"
	"time"
)

// Usage is how full one file system is.
type Usage struct {
	Mount       string
	Total, Free uint64
}

// LocalSources are EasyManager's own checks: the disks and its own certificate.
// The functions are injected, so the thresholds are tested without a host.
type LocalSources struct {
	Disks func() []Usage
	// CertNotAfter is when EasyManager's own certificate expires.
	CertNotAfter func() (time.Time, error)
}

// Thresholds of the manager_alert rule.
const (
	DiskWarnPercent = 85
	DiskCritPercent = 95
	CertWarnDays    = 30
	CertCritDays    = 7
)

// Conditions returns EasyManager's own problems now, under the manager_alert rule.
func (l LocalSources) Conditions(now time.Time) []Condition {
	var out []Condition
	if l.Disks != nil {
		for _, d := range l.Disks() {
			if d.Total == 0 {
				continue
			}
			used := int((d.Total - min(d.Free, d.Total)) * 100 / d.Total)
			sev := ""
			switch {
			case used >= DiskCritPercent:
				sev = SevCritical
			case used >= DiskWarnPercent:
				sev = SevWarning
			}
			if sev != "" {
				out = append(out, Condition{Rule: RuleManagerAlert, Key: "manager:disk:" + d.Mount, Severity: sev, Source: "EasyManager",
					Title:  fmt.Sprintf("EasyManager's disk %s is %d%% full", d.Mount, used),
					Detail: fmt.Sprintf("%d MiB free of %d MiB.", d.Free>>20, d.Total>>20)})
			}
		}
	}
	if l.CertNotAfter != nil {
		if na, err := l.CertNotAfter(); err == nil && !na.IsZero() {
			days := int(na.Sub(now).Hours() / 24)
			title := ""
			sev := SevWarning
			switch {
			case now.After(na):
				title, sev = "EasyManager's certificate has expired", SevCritical
			case days < CertCritDays:
				title, sev = fmt.Sprintf("EasyManager's certificate expires in %d days", days), SevCritical
			case days < CertWarnDays:
				title = fmt.Sprintf("EasyManager's certificate expires in %d days", days)
			}
			if title != "" {
				out = append(out, Condition{Rule: RuleManagerAlert, Key: "manager:cert", Severity: sev, Source: "EasyManager", Title: title,
					Detail: "It is valid until " + na.UTC().Format("2006-01-02") + ". Renew it on System, Certificate."})
			}
		}
	}
	return out
}
