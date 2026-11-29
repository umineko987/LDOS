> **开发中**

# LDOS

**LoRA Dataset Operating Station**

[English](README_EN.md)

LDOS 是本地 LoRA 图像数据集工作台。从站点采集或从图库选图，在本机完成清洗、去重、打标和导出。

## 特性

- **搜索与采集**：搜索画师或粘贴链接，预览并采集 Danbooru、Pixiv、X、E-Hentai/ExHentai 和 Pawchive 的图片。
- **数据集处理**：逐张筛选，用感知哈希、SSCD 或 DINO 查找近似图，用本地模型打标，导出图片与同名 TXT 标注。
- **图库与审查**：查看原作品链接、编辑标注、恢复回收区图片。导出成品可单独审查，不影响原数据集。
- **数据集图谱**：查看图像聚簇和离群图，圈选图片批量打标或移出数据集。
- **任务与设置**：跟踪采集和处理进度，管理站点授权、代理与本地模型。

## 使用说明

桌面版支持 Linux x86_64，按[开发指南](docs/development.md)从源码运行。

## 配置与数据

- 配置入口为 `gallery-dl-backend/config.json`，可用 `GDL_BACKEND_CONFIG` 指定其他配置；路径相对配置文件解析。
- `GDL_BACKEND_HOST` / `GDL_BACKEND_PORT` 可覆盖监听地址与端口，默认使用回环地址。
- 用户凭据、代理订阅、数据库、下载文件和本地模型保存在配置指定的本地目录中，不纳入版本控制。
- 如需使用代理池，先添加订阅，再到设置的网络页面手动启动。登录和模型下载共用代理设置，采集使用站点策略。

## 致谢

LDOS 的部分站点采集适配参考了 [gallery-dl](https://codeberg.org/mikf/gallery-dl) 的提取器。感谢 Mike Fährmann 和所有贡献者对这些站点的长期研究与维护。

## 许可证

LDOS 采用 [Apache License 2.0](LICENSE) 开源许可，归属与第三方声明见 [NOTICE](NOTICE)。
