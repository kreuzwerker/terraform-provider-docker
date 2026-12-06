FROM docker.io/library/busybox:1.35.0

ARG APP_VERSION=dev
ENV APP_VERSION=${APP_VERSION}

COPY www /www
RUN echo "tftest-stack-app ${APP_VERSION}" > /www/version

EXPOSE 8080
CMD ["httpd", "-f", "-p", "8080", "-h", "/www"]
