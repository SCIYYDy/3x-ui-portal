package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/SCIYYDy/3x-ui-portal/internal/model"
)

func (s *Store) CreateTutorial(ctx context.Context, t model.Tutorial) (model.Tutorial, error) {
	now := time.Now().UTC()
	t.Title = strings.TrimSpace(t.Title)
	if t.Platform == "" {
		t.Platform = "general"
	}
	pub := 0
	if t.Published {
		pub = 1
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO tutorials(title, platform, content, sort_order, published, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?)
	`, t.Title, t.Platform, t.Content, t.SortOrder, pub, formatTime(now), formatTime(now))
	if err != nil {
		return model.Tutorial{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.Tutorial{}, err
	}
	return s.GetTutorial(ctx, id)
}

func (s *Store) UpdateTutorial(ctx context.Context, t model.Tutorial) (model.Tutorial, error) {
	now := time.Now().UTC()
	pub := 0
	if t.Published {
		pub = 1
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE tutorials
		SET title = ?, platform = ?, content = ?, sort_order = ?, published = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(t.Title), t.Platform, t.Content, t.SortOrder, pub, formatTime(now), t.ID)
	if err != nil {
		return model.Tutorial{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.Tutorial{}, ErrNotFound
	}
	return s.GetTutorial(ctx, t.ID)
}

func (s *Store) DeleteTutorial(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM tutorials WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetTutorial(ctx context.Context, id int64) (model.Tutorial, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, title, platform, content, sort_order, published, created_at, updated_at
		FROM tutorials WHERE id = ?
	`, id)
	return scanTutorial(row)
}

func (s *Store) ListTutorials(ctx context.Context, publishedOnly bool) ([]model.Tutorial, error) {
	query := `SELECT id, title, platform, content, sort_order, published, created_at, updated_at FROM tutorials`
	if publishedOnly {
		query += ` WHERE published = 1`
	}
	query += ` ORDER BY sort_order ASC, id ASC`

	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Tutorial
	for rows.Next() {
		t, err := scanTutorial(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	if list == nil {
		list = []model.Tutorial{}
	}
	return list, rows.Err()
}

func scanTutorial(r rowScanner) (model.Tutorial, error) {
	var t model.Tutorial
	var pub int
	var createdRaw, updatedRaw string
	err := r.Scan(&t.ID, &t.Title, &t.Platform, &t.Content, &t.SortOrder, &pub, &createdRaw, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Tutorial{}, ErrNotFound
	}
	if err != nil {
		return model.Tutorial{}, err
	}
	t.Published = pub != 0
	t.CreatedAt = parseTime(createdRaw)
	t.UpdatedAt = parseTime(updatedRaw)
	return t, nil
}

// SeedDefaultTutorials populates starter Chinese tutorials once on first boot.
func (s *Store) SeedDefaultTutorials(ctx context.Context) error {
	_, seeded, err := s.GetRawSetting(ctx, settingKeyTutorialsSeeded)
	if err != nil {
		return err
	}
	if seeded {
		return nil
	}

	var cnt int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tutorials`).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return s.SetRawSetting(ctx, settingKeyTutorialsSeeded, "1")
	}

	defaults := []model.Tutorial{
		{
			Title:     "Windows 快速上手：v2rayN 与 Clash Verge Rev",
			Platform:  "windows",
			SortOrder: 10,
			Published: true,
			Content: `## 方式一：Clash Verge Rev（推荐，支持规则分流）

1. 前往本门户 **「软件下载」** 页面下载 Windows 版 **Clash Verge Rev** 安装包并完成安装。
2. 回到本门户 **「个人中心」**，点击 **「一键导入 Clash」** 按钮，或在客户端 **「订阅」** 页面粘贴您的 Clash 订阅链接。
3. 导入完成后，在左侧 **「代理」** 中选择「节点选择」或「自动测速」。
4. 在左侧 **「设置」** 中打开 **「系统代理」** 开关，即可开始使用。

---

## 方式二：v2rayN

1. 下载并解压 **v2rayN**（建议使用带 Core 的完整包）。
2. 打开 v2rayN，点击顶部菜单 **「订阅分组」→「订阅分组设置」→「添加」**。
3. 备注任意填写，地址栏粘贴您在个人中心复制的 **V2Ray 订阅链接**，点击确定。
4. 点击 **「订阅分组」→「更新全部订阅（不通过代理）」** 拉取节点列表。
5. 选中任意节点按 ` + "`Enter`" + ` 设为活动服务器，底部状态栏将系统代理切换为 **「自动配置系统代理」**，路由模式选择 **「绕过大陆」**。
`,
		},
		{
			Title:     "macOS 快速上手：Clash Verge Rev",
			Platform:  "macos",
			SortOrder: 20,
			Published: true,
			Content: `## 使用 Clash Verge Rev（Apple Silicon / Intel 通用）

1. 在本门户 **「软件下载」** 中选择对应芯片架构（Apple Silicon ` + "`aarch64`" + ` 或 Intel ` + "`x64`" + `）的 **Clash Verge Rev** 安装包。
2. 双击 ` + "`.dmg`" + ` 将应用拖入 **Applications（应用程序）** 文件夹。
   - 若首次打开提示「无法验证开发者」或「已损坏」，请在终端执行：
   ` + "```bash\nxattr -cr \"/Applications/Clash Verge.app\"\n```" + `
3. 打开 Clash Verge Rev，在门户 **「个人中心」** 点击 **「一键导入 Clash」**，或复制 Clash 订阅链接手动导入。
4. 开启右上角或设置中的 **「系统代理」**（如需接管终端/全应用流量，可启用 TUN 模式）。
`,
		},
		{
			Title:     "iOS / iPadOS 快速上手：Shadowrocket（小火箭）",
			Platform:  "ios",
			SortOrder: 30,
			Published: true,
			Content: `## 使用 Shadowrocket（小火箭）

1. 使用非中国大陆区 Apple ID 在 App Store 下载安装 **Shadowrocket**。
2. 在手机 Safari 浏览器中打开本门户并登录 **「个人中心」**。
3. **方式 A（最简单）**：直接点击订阅卡片中的 **「一键导入 Shadowrocket」**，系统将自动跳转并导入节点订阅。
4. **方式 B（扫码导入）**：点击订阅卡片中的 **「二维码」**，打开 Shadowrocket 点击左上角扫码图标扫描即可。
5. **推荐设置**：
   - 将 **「全局路由」** 设置为 **「配置」**（国内直连、海外走代理）。
   - 进入 **「设置」→「订阅」**，开启 **「打开时更新」**，保持节点自动同步。
6. 选中节点后打开顶部连接开关，首次连接按提示允许添加 VPN 配置。
`,
		},
		{
			Title:     "Android 快速上手：v2rayNG / Hiddify",
			Platform:  "android",
			SortOrder: 40,
			Published: true,
			Content: `## 方式一：v2rayNG（轻量稳定）

1. 在 **「软件下载」** 页面下载最新 **v2rayNG** APK 安装包（常见机型选 ` + "`arm64-v8a`" + `）并安装。
2. 在门户 **「个人中心」** 复制您的 **V2Ray 订阅链接**。
3. 打开 v2rayNG，点击左上角菜单 **「订阅分组设置」→ 右上角 ` + "`+`" + `**，粘贴订阅链接并保存。
4. 返回主界面，点击右上角菜单 **「更新订阅」**。
5. 建议在设置中将 **「预定义规则」** 设为 **「绕过局域网及大陆地址」**，选择节点后点击右下角启动按钮即可。

---

## 方式二：Hiddify（全平台现代界面）

1. 安装 **Hiddify** 客户端。
2. 复制个人中心的 **通用订阅链接**，在 Hiddify 首页点击 **「+ 新增配置文件」→「从剪贴板添加」**。
3. 区域选择 **「中国（CN）」** 自动启用国内直连分流，点击中间大圆按钮一键连接。
`,
		},
		{
			Title:     "常见问题与订阅安全须知",
			Platform:  "general",
			SortOrder: 50,
			Published: true,
			Content: `## 常见问题

### 1. 订阅更新失败或节点全部超时怎么办？
- 先检查本机系统时间是否准确（误差超过 60 秒会导致 TLS/REALITY/VMess 校验失败）。
- 在 **「个人中心」** 确认您的账号状态为 **正常**，且剩余流量与有效期充足。
- 尝试关闭旧代理后再刷新订阅链接。

### 2. 如何保护个人订阅安全？
- 您的订阅链接包含个人专属凭证，**请勿分享给他人或上传到公共平台**。
- 如怀疑订阅链接泄露，请立即前往 **「个人中心」** 点击 **「重置订阅链接」**，旧链接将立即失效，之后在客户端重新导入新链接即可。

### 3. 流量统计与重置周期
- 门户会自动汇总您在所有节点上的总流量（上传 + 下载）。
- 若套餐配置了月度/周期重置，到达重置日期后流量会自动清零并恢复使用。
`,
		},
	}

	for _, item := range defaults {
		if _, err := s.CreateTutorial(ctx, item); err != nil {
			return err
		}
	}
	return s.SetRawSetting(ctx, settingKeyTutorialsSeeded, "1")
}
