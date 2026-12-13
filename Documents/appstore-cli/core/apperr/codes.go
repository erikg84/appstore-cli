package apperr

// Stable error codes. A code is never renamed or reused for a different
// meaning; retire a code by leaving it in the catalog.
const (
	// Generic / local
	CodeUsageError          = "USAGE_ERROR"
	CodeUnknownApp          = "UNKNOWN_APP"
	CodeNoASCID             = "NO_ASC_ID"
	CodeNoPlayPackage       = "NO_PLAY_PACKAGE"
	CodeMissingCredentials  = "MISSING_CREDENTIALS"
	CodeRefusedNeedsYes     = "REFUSED_NEEDS_YES"
	CodeServerUnsupported   = "SERVER_UNSUPPORTED"
	CodeServerUnreachable   = "SERVER_UNREACHABLE"
	CodeServerError         = "SERVER_ERROR"
	CodeDiagChecksFailed    = "DIAG_CHECKS_FAILED"
	CodeNetworkError        = "NETWORK_ERROR"
	CodeTimeout             = "TIMEOUT"
	CodeUpstreamUnavailable = "UPSTREAM_UNAVAILABLE"
	CodeUpstreamRejected    = "UPSTREAM_REJECTED"
	CodePartialFailure      = "PARTIAL_FAILURE"
	CodeUnknownError        = "UNKNOWN_ERROR"
	CodeArtifactInvalid     = "ARTIFACT_INVALID"
	CodeVersionNotFound     = "VERSION_NOT_FOUND"
	CodeVersionAmbiguous    = "VERSION_AMBIGUOUS_PLATFORM"
	CodeVersionDeleteState  = "VERSION_DELETE_REFUSED_STATE"
	CodeVersionNotEditable  = "VERSION_NOT_EDITABLE"
	CodeNotesTooLong        = "NOTES_TOO_LONG"
	CodeJournalUnavailable  = "JOURNAL_UNAVAILABLE"
	CodeErrorCodeNotFound   = "ERROR_CODE_NOT_FOUND"
	CodePlaybookNotFound    = "PLAYBOOK_NOT_FOUND"

	// Firebase
	CodeFirebaseAuth = "FIREBASE_AUTH_ERROR"
	CodeFirebaseAPI  = "FIREBASE_API_ERROR"
	CodeCrashlytics  = "CRASHLYTICS_ERROR"

	// Google Play
	CodePlayWrongSigningKey   = "PLAY_WRONG_SIGNING_KEY"
	CodePlayPackageNoAccess   = "PLAY_PACKAGE_NOT_FOUND_OR_NO_ACCESS"
	CodePlayVersionCodeUsed   = "PLAY_VERSIONCODE_ALREADY_USED"
	CodePlayRolloutInProgress = "PLAY_ROLLOUT_IN_PROGRESS"
	CodePlayNoRolloutToChange = "PLAY_NO_ROLLOUT_TO_CHANGE"
	CodePlayNothingToPromote  = "PLAY_NOTHING_TO_PROMOTE"
	CodePlayPackageMismatch   = "PLAY_PACKAGE_MISMATCH"
	CodePlayDraftAppStatus    = "PLAY_DRAFT_APP_RELEASE_STATUS"
	CodePlayAuthFailed        = "PLAY_AUTH_FAILED"
	CodePlayRateLimit         = "PLAY_RATE_LIMIT"

	// App Store Connect
	CodeASCStateVersionNotDeletable    = "ASC_STATE_ERROR_VERSION_NOT_DELETABLE"
	CodeASCStateError                  = "ASC_STATE_ERROR"
	CodeASCAgeRatingIncomplete         = "ASC_AGE_RATING_INCOMPLETE"
	CodeReviewNotFound                 = "REVIEW_NOT_FOUND"
	CodeReviewResponseExists           = "REVIEW_RESPONSE_EXISTS"
	CodeReviewResponseTooLong          = "REVIEW_RESPONSE_TOO_LONG"
	CodeReviewResponseNotAllowed       = "REVIEW_RESPONSE_NOT_ALLOWED"
	CodeASCResolutionCenterUnavailable = "ASC_RESOLUTION_CENTER_NOT_AVAILABLE"
	CodeASCAgreementRequired           = "ASC_AGREEMENT_REQUIRED"
	CodeASCAuth401                     = "ASC_AUTH_401"
	CodeASCAuth403                     = "ASC_AUTH_403"
	CodeASCBuildNotValid               = "ASC_BUILD_NOT_VALID"
	CodeASCBuildProcessing             = "ASC_BUILD_PROCESSING"
	CodeASCBuildInvalid                = "ASC_BUILD_INVALID"
	CodeASCBuildNumberNotHigher        = "ASC_BUILD_NUMBER_NOT_HIGHER"
	CodeASCMissingWhatsNew             = "ASC_MISSING_WHATS_NEW"
	CodeASCMissingScreenshots          = "ASC_MISSING_METADATA_SCREENSHOTS"
	CodeASCMissingMetadata             = "ASC_MISSING_METADATA"
	CodeASCExportCompliance            = "ASC_EXPORT_COMPLIANCE_MISSING"
	CodeASCReviewInProgress            = "ASC_REVIEW_ALREADY_IN_PROGRESS"
	CodeASCCertLimit                   = "ASC_CERT_LIMIT_REACHED"
	CodeASCTimeout                     = "ASC_TIMEOUT"
	CodeASCRateLimit                   = "ASC_RATE_LIMIT"
	CodeASCNotFound                    = "ASC_NOT_FOUND"

	// Signing management (appctl signing ...)
	CodeSigningCertInUse       = "SIGNING_CERT_IN_USE"
	CodeSigningLastDistCert    = "SIGNING_LAST_DISTRIBUTION_CERT"
	CodeSigningProfileInUse    = "SIGNING_PROFILE_IN_USE"
	CodeSigningProfileMismatch = "SIGNING_PROFILE_MISMATCH"
	CodeSigningTargetNotFound  = "SIGNING_TARGET_NOT_FOUND"
	CodeSigningTargetAmbiguous = "SIGNING_TARGET_AMBIGUOUS"

	// altool
	CodeAltoolAuthFailed = "ALTOOL_AUTH_FAILED"
	CodeAltoolNotFound   = "ALTOOL_NOT_FOUND"
	CodeAppleNeedsMacOS  = "APPLE_UPLOAD_NEEDS_MACOS"

	// iOS signing (xcodebuild / codesign, outside appctl but seen in the release flow)
	CodeIOSKeychainLocked  = "IOS_SIGNING_KEYCHAIN_LOCKED"
	CodeIOSNoDistIdentity  = "IOS_NO_DISTRIBUTION_IDENTITY"
	CodeIOSProfileMismatch = "IOS_PROFILE_NOT_INSTALLED_OR_MISMATCH"
	CodeIOSSPMNoProfiles   = "IOS_SPM_TARGET_DOES_NOT_SUPPORT_PROFILES"
)
