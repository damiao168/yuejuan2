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
RUN npm ci --workspace apps/web-admin --workspace apps/student-portal --include-workspace-root

COPY packages/design-tokens packages/design-tokens
COPY packages/auth-client packages/auth-client
COPY packages/sdk packages/sdk
COPY packages/ui packages/ui
# 路由权限声明从权威角色矩阵生成，生产类型检查也需要它。
COPY contracts/authorization contracts/authorization
COPY apps/web-admin apps/web-admin
COPY apps/student-portal apps/student-portal
# Vite 参数在构建时写入静态资源；启动最终 Nginx 容器时再设环境变量不会改写页面。
ARG VITE_API_BASE_URL=
ARG VITE_RELEASE_ID=local
ENV VITE_API_BASE_URL=${VITE_API_BASE_URL}
ENV VITE_RELEASE_ID=${VITE_RELEASE_ID}
RUN npm --workspace apps/web-admin run build
# 两端共用同源 Nginx；学生入口与资源需随同一镜像发布，不能沿用旧容器里的学生文件。
RUN npm --workspace apps/student-portal run build

FROM ${WEB_RUNTIME_IMAGE}

# 旧部署可能仍用固定摘要的传统 Nginx 基础镜像，统一从可写目录启动非特权进程。
COPY apps/web-admin/nginx-runtime.conf /etc/nginx/nginx.conf
COPY apps/web-admin/nginx.conf /etc/nginx/conf.d/default.conf
COPY --from=builder /src/apps/web-admin/dist /usr/share/nginx/html
COPY --from=builder /src/apps/student-portal/dist /usr/share/nginx/html/student

USER 101:101
EXPOSE 8080
