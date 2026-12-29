ARG BASE_IMAGE=ai-box-base
FROM ${BASE_IMAGE}
COPY ai-box-status /usr/local/bin/ai-box-status
COPY entrypoint.sh /usr/local/bin/ai-box-entrypoint
COPY fake-harness /usr/local/bin/fake-harness
RUN chmod 0755 /usr/local/bin/ai-box-status /usr/local/bin/ai-box-entrypoint /usr/local/bin/fake-harness
ENTRYPOINT ["/usr/local/bin/ai-box-entrypoint"]
