package apps

const (
	// OfficialSourceName is the default subscribed plugin index source.
	OfficialSourceName = "official"
	// OfficialSourceURL points to the official aggregated PVM app plugin index.
	OfficialSourceURL = "https://raw.githubusercontent.com/BitterOrange/pvm-apps/master/index.json"
)

// OfficialPublicKey is the pinned OpenSSH ECDSA P-384 public key that signs
// BitterOrange/pvm-apps index.json.sig (SHA256:Z3HUI0D1YUwiVvCMDedn80FjovmbhvsYJMXRfNpEGc4).
var OfficialPublicKey = "ecdsa-sha2-nistp384 AAAAE2VjZHNhLXNoYTItbmlzdHAzODQAAAAIbmlzdHAzODQAAABhBIp+MZGiIvBIldsf8fXd69cHci4rGD3Fm7JrqBMkgaZWJ+JXn4tdJ764S74J/D18QQvJ0ZHPvFDIlOmiBhI65vSkxTRVb89ELAjZ3MlOaA6T2xqXcXaKCz69BrIK/voyHw== pvm-apps-official@v1"
