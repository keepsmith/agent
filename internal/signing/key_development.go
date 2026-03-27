//go:build !staging && !production

package signing

import _ "embed"

//go:embed keys/stackforger_development.asc
var pubKey []byte
