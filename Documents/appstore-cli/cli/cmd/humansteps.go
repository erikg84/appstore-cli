package cmd

import (
	"errors"
	"strings"

	"google.golang.org/api/googleapi"

	"github.com/dallaslabs/appctl/core/apperr"
)

// The exact console steps only the owner can do. They are repeated in `appctl help human-steps`.
const (
	playReportsGrantStep = `in Play Console open Users and permissions, open the service account (the client_email of PLAY_KEY_FILE), and under Account permissions tick "View app information and download bulk reports (read-only)" for the developer account; save, wait a few minutes (up to a day for the bucket ACL to propagate), then run appctl diagnose --store google`
	asciiHelpHumanSteps  = "appctl help human-steps"
)

// playReportsErr turns a GCS 403/401 on the Play bulk-reports bucket into HUMAN_ACTION_REQUIRED with the console
// step, instead of the opaque UPSTREAM_REJECTED. Other errors pass through unchanged.
func playReportsErr(err error) error {
	if err == nil {
		return nil
	}
	var typed *apperr.Error
	if errors.As(err, &typed) {
		return err
	}
	var g *googleapi.Error
	low := strings.ToLower(err.Error())
	forbidden := (errors.As(err, &g) && (g.Code == 403 || g.Code == 401)) ||
		strings.Contains(low, "storage.objects") || (strings.Contains(low, "pubsite") && strings.Contains(low, "403"))
	if !forbidden {
		return err
	}
	return humanErr(playReportsGrantStep,
		act("appctl diagnose --store google", "re-check the bulk-reports grant after the console change (check play.reports_bucket)"),
		act(asciiHelpHumanSteps, "every console step appctl cannot do"))
}
