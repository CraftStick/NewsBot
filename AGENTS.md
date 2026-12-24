# ParserNewsBot

- Локальный бот не рабочий: `TELEGRAM_BOT_TOKEN` в локальном `.env` недействителен (401 Unauthorized). Не пытайся запускать и отправлять через локальный `.env`.
- Рабочий бот крутится на сервере `germany010` (ssh из `~/.ssh/config`), systemd-сервис `treesheild-newsbot`, каталог `/opt/treesheild-newsbot`.
- Чтобы выкатить изменения: собрать Linux-бинарник (`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags "-s -w" -o /tmp/treesheild-newsbot-linux ./cmd/treesheild-newsbot`), скопировать на `germany010:/opt/treesheild-newsbot/`, заменить `/opt/treesheild-newsbot/treesheild-newsbot` (с бэкапом) и `systemctl restart treesheild-newsbot`.
- Логи и состояние: `journalctl -u treesheild-newsbot` и `/opt/treesheild-newsbot/.mini_seen`.
