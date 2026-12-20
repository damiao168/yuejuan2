# EduGrade 学生端

独立的学生成绩门户。它只调用学生范围的已发布成绩 API：

- `GET /api/v1/student/exams`
- `GET /api/v1/student/exams/{examId}/result`
- `GET /api/v1/student/exams/{examId}/questions/{questionId}`

不加载管理端、阅卷端或模型治理数据。开发时运行 `npm --workspace @edugrade/student-portal run dev`，默认端口为 `5174`。

开发首页使用 `/`，生产入口保留 `/student/`，考试详情为 `/student/exams/{examId}`。根入口的旧片段书签会转换为新地址。

独立镜像由 `apps/student-portal/Dockerfile` 构建。启用 Compose 的 `student-portal` profile 可启动学生静态站、学生网关和边缘代理。学校账号在学生域直接登录，使用公共设备会话。

学校 HTTPS 入口按域名将学生站流量转发到宿主机 `127.0.0.1:8092`，管理站流量仍交给管理入口。学生网关默认签发 host-only 的 `edugrade_student_session` 和 `edugrade_student_device`，需要 HTTPS。学生代理只回源学生业务、学校查询和门户实际使用的认证 API。管理域沿用独立名称，并可将原 `/student/` 书签重定向到学生域，保留路径和查询参数。自定义 Compose 子网时，为学生边缘配置不同于管理边缘的固定地址 `EDUGRADE_STUDENT_PROXY_IP`。预生产和生产环境在 `COMPOSE_PROFILES` 声明 `student-portal`，预检会验证该地址、回源端口、独立 Cookie 名称及 `EDUGRADE_STUDENT_PORTAL_IMAGE` 的不可变摘要。
