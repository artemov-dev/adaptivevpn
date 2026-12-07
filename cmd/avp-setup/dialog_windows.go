package main

import "adaptivevpn/internal/windialog"

func setupDialog() []byte {
	return windialog.Template("AdaptiveVPN — Настроить VPS", 296, 175, []windialog.Item{
		{ID: 0xffff, Class: windialog.Static, X: 12, Y: 12, Width: 272, Height: 9, Text: "SSH-алиас или user@адрес"},
		{ID: idSSHTarget, Class: windialog.Edit, Extended: windialog.EditEdge, Style: windialog.TabStop | windialog.AutoScroll, X: 12, Y: 24, Width: 272, Height: 14},
		{ID: 0xffff, Class: windialog.Static, X: 12, Y: 47, Width: 124, Height: 9, Text: "SSH-порт (пусто — из SSH)"},
		{ID: 0xffff, Class: windialog.Static, X: 154, Y: 47, Width: 130, Height: 9, Text: "UDP-порт VPN"},
		{ID: idSSHPort, Class: windialog.Edit, Extended: windialog.EditEdge, Style: windialog.TabStop | 0x2000, X: 12, Y: 59, Width: 130, Height: 14},
		{ID: idVPNPort, Class: windialog.Edit, Extended: windialog.EditEdge, Style: windialog.TabStop | 0x2000, X: 154, Y: 59, Width: 130, Height: 14},
		{ID: 0xffff, Class: windialog.Static, X: 12, Y: 83, Width: 272, Height: 24, Text: "Если OpenSSH запросит подтверждение, сверьте отпечаток ключа хоста. Пароль вводится в окне SSH."},
		{ID: idStatus, Class: windialog.Static, X: 12, Y: 111, Width: 272, Height: 28, Text: "Профиль сохранится в каталоге текущего пользователя Windows."},
		{ID: idOK, Class: windialog.Button, Style: windialog.TabStop | 1, X: 12, Y: 149, Width: 75, Height: 15, Text: "Установить"},
		{ID: idProfile, Class: windialog.Button, Style: windialog.TabStop, X: 94, Y: 149, Width: 107, Height: 15, Text: "Открыть папку профиля"},
		{ID: idCancel, Class: windialog.Button, Style: windialog.TabStop, X: 210, Y: 149, Width: 74, Height: 15, Text: "Закрыть"},
	})
}
