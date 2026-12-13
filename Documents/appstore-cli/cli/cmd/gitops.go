package cmd

import (
	"context"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
)

type gitResult struct {
	Committed bool   `json:"committed"`
	Commit    string `json:"commit,omitempty"`
	Pushed    bool   `json:"pushed"`
	Branch    string `json:"branch,omitempty"`
	Message   string `json:"message,omitempty"`
}

func git(ctx context.Context, repo string, args ...string) (string, error) {
	res, err := runProc(ctx, procSpec{Dir: repo, Name: "git", Args: args, Quiet: true})
	return strings.TrimSpace(res.Tail), err
}

// commitAndPush commits exactly the given files and, with push, pushes the
// current branch to origin main. It never force-pushes, never opens a PR,
// never uses worktrees, and only pushes owner repos (profile.OwnerRepo and an
// erikg84/* origin). Committing locally is always allowed.
func commitAndPush(ctx context.Context, repo string, prof config.Profile, files []string, message string, push bool) (gitResult, error) {
	res := gitResult{Message: message}
	if push {
		url := gitRemoteURL(repo)
		if !prof.OwnerRepo || !strings.Contains(url, "erikg84/") {
			return res, apperr.Newf(apperr.CodeGitPushRefused, "refusing to push: origin %s is not an owner repo (profile owner_repo=%v); commit locally only", redactURL(url), prof.OwnerRepo)
		}
	}
	branch, err := git(ctx, repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return res, err
	}
	res.Branch = branch
	if push && branch != "main" {
		return res, apperr.Newf(apperr.CodeGitPushRefused, "refusing to push: branch is %q, appctl pushes main only", branch)
	}
	if len(files) == 0 {
		return res, nil
	}
	if _, err := git(ctx, repo, append([]string{"add", "--"}, files...)...); err != nil {
		return res, err
	}
	if out, _ := git(ctx, repo, append([]string{"diff", "--cached", "--name-only", "--"}, files...)...); strings.TrimSpace(out) == "" {
		return res, nil // nothing staged: already committed (idempotent)
	}
	if _, err := git(ctx, repo, append([]string{"commit", "-m", message, "--only", "--"}, files...)...); err != nil {
		return res, err
	}
	res.Committed = true
	res.Commit, _ = git(ctx, repo, "rev-parse", "--short", "HEAD")
	if push {
		if _, err := git(ctx, repo, "push", "origin", "main"); err != nil {
			return res, err
		}
		res.Pushed = true
	}
	return res, nil
}
