package secretkey

import "testing"

func TestClassify(t *testing.T) {
	secret := []string{
		"password", "passwd", "secret", "md5secret", "vmsecret", "remotesecret", "requirepass", "masterauth",
		"api_key", "apikey", "API_KEY", "token", "auth_token", "bearer_token", "client_secret", "secret_key",
		"provisioning_key", "hss_key", "hss_provisioning_key", "ari_password", "db_password", "mysql-pass",
		"tls-key-file-pass", "tls-client-key-file-pass", "janus-secret", "flow_token_secret", "private_key_password",
		"basicAuthPassword", "outbound_auth/password", "inbound_auth/password", "md5_cred", "capture_password",
		"bind_password", "admin_password", "report-password", "DB_PASS", "DBPASS", "psk", "ipsec_psk",
		"passphrase", "credentials", "credential", "mask_key", "password_hash", "ha1", "authtoken", "privatekey",
		"xmpp_password", "restore_passwd", "SetCredential",
	}
	for _, k := range secret {
		if !Is(k) {
			t.Errorf("%q: want secret", k)
		}
	}
	plain := []string{
		"keepalive", "keep_alive", "tcp_keepalive", "bypass", "dtls-passive", "pass_through", "passthrough", "monkey",
		"password_format", "password_column", "password_column_2", "plain_password_column", "auth_password_avp",
		"key_password_mode", "secret_file", "token_expiry", "token-size", "innodb-ft-max-token-size",
		"max-password-errors", "default-password-lifetime", "connect-expired-password",
		"disconnect-on-expired-password", "strict-password-validation", "old-passwords", "password_file",
		"key", "keys", "primary_key", "public_key", "key_id", "key_type", "keyfile", "ari_port", "ari_user",
		"ari_app", "username", "user", "auth", "auth_type", "type", "secret_name", "token_endpoint", "password_min_length",
		"tokens_per_second", "rotation_interval", "ssh_host_key", "cert_key", "LoadCredential", "ImportCredential", "minpassword", "externpass", "externpassnotify", "TLS_Cred",
	}
	for _, k := range plain {
		if Is(k) {
			t.Errorf("%q: want not secret", k)
		}
	}
	if Classify("provisioning_key") != Key || Classify("password") != Password {
		t.Error("classes")
	}
}

func TestExcluded(t *testing.T) {
	for _, k := range []string{"password_format", "max-password-errors", "connect-expired-password", "innodb-ft-min-token-size"} {
		if !Excluded(k) {
			t.Errorf("%q: want excluded", k)
		}
	}
	for _, k := range []string{"password", "requirepass", "report-password"} {
		if Excluded(k) {
			t.Errorf("%q: want not excluded", k)
		}
	}
}

func TestValueChecks(t *testing.T) {
	if !PathLike("/etc/tls/key.pem") || PathLike("abc/def") || !NotAValue("Yes") || NotAValue("hunter22") {
		t.Error("value checks")
	}
}
