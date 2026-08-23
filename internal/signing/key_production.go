//go:build production

package signing

import _ "embed"

//go:embed keys/keepsmith_production.asc
var pubKey []byte
