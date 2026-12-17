# 个人商店源（source.json）

这个目录托管个人商店清单 `source.json`，面板「商店源」页可添加它：
`https://raw.githubusercontent.com/<owner>/<repo>/refs/heads/<branch>/lightpanel-store/source.json`

## 格式

顶层是应用数组，每个条目字段（缺省字段可省略）：

```json
[
  {
    "name": "应用显示名",
    "desc": "一句话介绍",
    "icon": "fa-solid fa-xxx（FontAwesome 图标类名，可选）",
    "url": "下载地址，支持 {{arch}} {{os}} 模板（安装时替换为当前架构/系统）",
    "cmd": "启动命令（工作目录为应用目录）",
    "setup_cmd": "首次安装后执行的初始化命令（可选）",
    "author": "作者",
    "version": "版本号（可选）",
    "auto_extract": true,
    "make_exec": true,
    "port": 8080,
    "ask_params": false,
    "params_hint": "安装时向用户询问的参数说明（可选）"
  }
]
```

## 约束

- `url` 必须是公共网络 HTTP/HTTPS（面板会拒绝私有地址）
- 下载建议支持 `{{arch}}`/`{{os}}` 模板，适配 amd64/arm64 等多架构
- `auto_extract`：下载的是压缩包时开启（解压后删包）
- `make_exec`：解压后 chmod +x（脚本类程序）
- 新增条目直接追加到数组，保存即生效（面板商店页有刷新按钮）
