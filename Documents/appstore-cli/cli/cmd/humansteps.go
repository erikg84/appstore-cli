package cmd

import (
	"errors"
	"fmt"
	"strings"

	"google.golang.org/api/googleapi"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/play"
)

// The exact console steps only the owner can do. They are repeated in `appctl help human-steps`.
const (
	playFinancialGrantStep = `in Play Console open Users and permissions, open the service account (the client_email of PLAY_KEY_FILE), and under Account permissions tick "View financial data, orders, and cancellation survey responses" (read-only); save, wait for it to propagate (up to 24 hours), then retry`
	asciiHelpHumanSteps    = "appctl help human-steps"
)

// playReportsGrantStep names both possible causes of a 403 on the bulk-reports bucket: GCS answers 403 for a missing
// permission and for a bucket that does not exist, so appctl cannot tell them apart and never guesses a bucket id.
func playReportsGrantStep() string {
	id, src := play.ReportsBucket()
	return fmt.Sprintf(`the 403 on bucket %s (from %s) has two possible causes. (a) Access granted in Play Console but not yet propagated to the reports bucket: if the Console shows the service account (the client_email of PLAY_KEY_FILE) Active with "View app information and download bulk reports (read-only)" and the bucket id below matches the Console, this is it; Google can take up to 24 hours, so retry later (appctl diagnose --store google, check play.reports_bucket). (b) The bucket id is wrong: open Play Console > Download reports > any report > "Copy Cloud Storage URI", read the id in gs://pubsite_prod_<id>/..., and export PLAY_REPORTS_BUCKET=pubsite_prod_<id> (appctl never guesses it)`, id, src)
}

func isForbidden(err error) bool {
	var g *googleapi.Error
	low := strings.ToLower(err.Error())
	return (errors.As(err, &g) && (g.Code == 403 || g.Code == 401)) ||
		strings.Contains(low, "storage.objects") || (strings.Contains(low, "pubsite") && strings.Contains(low, "403"))
}

// playReportsErr turns a GCS 403/401 on the Play bulk-reports bucket into HUMAN_ACTION_REQUIRED naming both causes
// (grant not propagated, wrong bucket id), instead of the opaque UPSTREAM_REJECTED. Other errors pass through.
func playReportsErr(err error) error {
	if err == nil {
		return nil
	}
	var typed *apperr.Error
	if errors.As(err, &typed) || !isForbidden(err) {
		return err
	}
	return humanErr(playReportsGrantStep(),
		act("appctl diagnose --store google", "re-check the bulk-reports bucket (check play.reports_bucket shows the bucket id and where it came from)"),
		act(asciiHelpHumanSteps, "every console step appctl cannot do"))
}

// playFinancialErr is playReportsErr for the earnings and sales reports, which need a separate Play permission.
func playFinancialErr(err error) error {
	if err == nil {
		return nil
	}
	var typed *apperr.Error
	if errors.As(err, &typed) || !isForbidden(err) {
		return err
	}
	return humanErr("the financial reports answered 403. If the Console already shows the service account Active with the financial permission, it has not propagated to the reports bucket yet (up to 24 hours): retry later. Otherwise: "+playFinancialGrantStep+"; if installs/crash reports also fail, the bulk-reports grant or the bucket id is wrong too: "+playReportsGrantStep(),
		act("appctl diagnose --store google", "re-check the bulk-reports bucket"),
		act(asciiHelpHumanSteps, "every console step appctl cannot do"))
}
