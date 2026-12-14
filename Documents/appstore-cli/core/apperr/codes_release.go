package apperr

// Codes of the project / versioning / keystore / build / sign / release-run
// commands (appctl project, version, keystore, build, sign, release run, self).
const (
	CodeProjectProfileMissing   = "PROJECT_PROFILE_MISSING"
	CodeProjectCheckFailed      = "PROJECT_CHECK_FAILED"
	CodeVersionCollision        = "VERSION_COLLISION"
	CodeVersionSourceBad        = "VERSION_SOURCE_UNPARSEABLE"
	CodeKeystoreNotFound        = "KEYSTORE_NOT_FOUND"
	CodeKeystoreWrongKey        = "KEYSTORE_WRONG_KEY"
	CodeKeystorePasswordNone    = "KEYSTORE_PASSWORD_NOT_FOUND"
	CodeBuildFailed             = "BUILD_FAILED"
	CodeBuildArtifactMismatch   = "BUILD_ARTIFACT_MISMATCH"
	CodeGitDirtyTree            = "GIT_DIRTY_TREE"
	CodeGitPushRefused          = "GIT_PUSH_REFUSED"
	CodeSignHostUnreachable     = "SIGN_HOST_UNREACHABLE"
	CodeSignPreconditionFailed  = "SIGN_PRECONDITION_FAILED"
	CodeSignExportFailed        = "SIGN_EXPORT_FAILED"
	CodeHumanActionRequired     = "HUMAN_ACTION_REQUIRED"
	CodeReleaseRunNotFound      = "RELEASE_RUN_NOT_FOUND"
	CodeReleaseVerifyMismatch   = "RELEASE_VERIFY_MISMATCH"
	CodeSelfInstallFailed       = "SELF_INSTALL_FAILED"
	CodePlayReviews7Day         = "PLAY_REVIEWS_7_DAY_WINDOW"
	CodeFirebaseProjectUnmapped = "FIREBASE_PROJECT_UNMAPPED"
	CodeVitalsUnavailable       = "VITALS_UNAVAILABLE"
	CodeCredsPushFailed         = "CREDS_PUSH_FAILED"
	CodeHostUnreachable         = "HOST_UNREACHABLE"
)
