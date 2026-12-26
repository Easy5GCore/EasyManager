package hapair

import (
	"path/filepath"

	"github.com/Easy5GCore/EasyManager/internal/appconfig"
	"github.com/Easy5GCore/EasyManager/internal/hajoin"
	"github.com/Easy5GCore/EasyManager/internal/tlsutil"
)

// Dir is the directory the API and the helper meet in, under the state directory.
func Dir(cfg appconfig.Config) string { return filepath.Join(cfg.StateDir, "ha") }

// ExchangeFor is the request and progress exchange of cfg.
func ExchangeFor(cfg appconfig.Config) Exchange { return Exchange{Dir: Dir(cfg)} }

// OfferFor is the join-code offer of this node: its HTTPS certificate's
// fingerprint is read at every call, and its pair-link key is made with the code.
func OfferFor(cfg appconfig.Config) *hajoin.Offer {
	return &hajoin.Offer{
		Dir: Dir(cfg),
		Fingerprint: func() (string, error) {
			s, err := tlsutil.NewStore(cfg.HTTP.TLSCert, cfg.HTTP.TLSKey)
			if err != nil {
				return "", err
			}
			ci, err := s.Info()
			if err != nil {
				return "", err
			}
			return ci.Fingerprint, nil
		},
		NewKey: NewWireGuardKey,
	}
}
