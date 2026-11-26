# SPDX-License-Identifier: MPL-2.0

FROM quay.io/openbao/openbao:2.5.0-beta20251125

COPY config.hcl /openbao/config/config.hcl
COPY entrypoint.sh /entrypoint.sh

USER root
RUN apk add --no-cache jq && chmod +x /entrypoint.sh && mkdir -p /openbao/data && chown -R openbao:openbao /openbao
USER openbao

ENTRYPOINT ["/entrypoint.sh"]
