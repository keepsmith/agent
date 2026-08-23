//go:build !staging && !production

package signing

import _ "embed"

//go:embed keys/keepsmith_development.asc
var pubKey []byte
