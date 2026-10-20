-- 004_theme_palettes.sql —— 主题体系 2 → 6 套（第二十轮，方案书 4.6.1）
--
-- 背景：第十九轮前主题只有 light / dark 一对；第二十轮按用户要求重构为
-- 3 浅 + 3 深共 6 套（paper / graphite / sand / graphite-dark / midnight /
-- espresso），并引入"跟随系统选用哪一对"的两个新偏好（VS Code 的
-- preferredLightColorTheme / preferredDarkColorTheme 同款模型）。
--
-- 本迁移做三件事：
--   ① 旧值映射：theme='light' → 'paper'（浅色默认，纸白）；
--                theme='dark'  → 'graphite-dark'（深色默认，石墨黑）。
--      这是**语义等价**的迁移：旧浅色是暖白纸面系、旧深色是中性深灰系，
--      各取新体系里最接近的一套，用户升级后看到的就是原来的样子。
--   ② 补两个新偏好的默认值（INSERT OR IGNORE：用户显式设过的值永远赢）。
--   ③ theme 的默认值本身由 003 播种为 'light'，经 ① 已改写为 'paper'；
--      全新库走 003 时播种的就是 'light'，同样被 ① 覆盖，无需再动 003
--      （迁移脚本一经发布即不可变，这是既有纪律）。
--
-- 白名单侧同步：internal/services/prefStore.go 的枚举已按新 id 集合扩展
-- （theme 6 值 + system；theme_light / theme_dark 各 3 值）。

UPDATE preferences SET value = 'paper'
  WHERE key = 'theme' AND value = 'light';

UPDATE preferences SET value = 'graphite-dark'
  WHERE key = 'theme' AND value = 'dark';

INSERT OR IGNORE INTO preferences(key, value) VALUES
  ('theme_light',              'paper'),
  ('theme_dark',               'graphite-dark');
