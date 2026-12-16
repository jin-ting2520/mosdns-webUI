# ICP 备案展示页

用于个人网站 ICP 备案审核期间展示的纯静态页面。

## 文件

- `index.html`：单文件页面，无外部资源、无 JavaScript、无登录/交互。
- 部署后默认监听服务器 `80` 端口。

## 修改占位信息

打开 `index.html`，搜索 `请填写` / `备案审核中`，替换为真实信息：

- 备案主体名称；
- 联系邮箱、联系地址（按备案信息填写）；
- ICP 备案号已设置为 `鄂ICP备2026076545号`，并链接到 `https://beian.miit.gov.cn/`；页面正文与页脚均已展示。

页面刻意保持“个人技术展示 / 非经营性”，不要添加下载、商城、公开注册、评论区等与备案性质不符的功能。

## 服务器部署

仓库提供 `install-icp-page.sh`，使用系统自带的 BusyBox httpd 在 80 端口提供静态页：

```bash
sudo bash deploy/icp/install-icp-page.sh
```

脚本会：

1. 复制静态页到 `/var/www/icp/index.html`；
2. 创建并启动 `icp-page.service`；
3. 在 `http://<服务器IP>/` 提供页面。

如果服务器已经安装 Nginx/Caddy，可以把 `index.html` 放入对应站点根目录替代本服务。

## 校验

```bash
curl -I http://127.0.0.1/
curl -s http://127.0.0.1/ | head
```

> 注意：国内服务器在 ICP 备案完成前，运营商可能会对域名 80/443 访问做拦截或返回 403。这是备案前的正常现象，页面本身在服务器本机应返回 200。
