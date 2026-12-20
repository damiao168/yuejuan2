ARG NODE_BUILD_IMAGE=node:24-alpine
ARG WEB_RUNTIME_IMAGE=nginxinc/nginx-unprivileged:1.29-alpine

FROM ${NODE_BUILD_IMAGE} AS builder
WORKDIR /src
COPY package.json package-lock.json ./
COPY apps/web-admin/package.json apps/web-admin/package.json
COPY apps/student-portal/package.json apps/student-portal/package.json
COPY apps/desktop-client/package.json apps/desktop-client/package.json
COPY packages/auth-client/package.json packages/auth-client/package.json
COPY packages/design-tokens/package.json packages/design-tokens/package.json
COPY packages/sdk/package.json packages/sdk/package.json
COPY packages/ui/package.json packages/ui/package.json
RUN npm ci --workspace apps/student-portal --include-workspace-root

COPY packages/auth-client packages/auth-client
COPY packages/design-tokens packages/design-tokens
COPY packages/sdk packages/sdk
COPY apps/student-portal apps/student-portal
# 独立域内直接登录，API 由该域的边缘代理同源转发。旧合并镜像沿用统一登录。
ENV VITE_STUDENT_STANDALONE_LOGIN=true
RUN npm --workspace apps/student-portal run build

FROM ${WEB_RUNTIME_IMAGE} AS runtime
COPY apps/web-admin/nginx-runtime.conf /etc/nginx/nginx.conf
COPY apps/student-portal/nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=builder /src/apps/student-portal/dist /usr/share/nginx/html/student
USER 101:101
EXPOSE 8080
