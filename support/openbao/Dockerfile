FROM quay.io/openbao/openbao:latest

COPY config.hcl /openbao/config/config.hcl
COPY entrypoint.sh /entrypoint.sh

USER root
RUN apk add --no-cache jq && chmod +x /entrypoint.sh && mkdir -p /openbao/data && chown -R openbao:openbao /openbao
USER openbao

ENTRYPOINT ["/entrypoint.sh"]
