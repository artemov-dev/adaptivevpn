package main

import (
	"encoding/binary"

	"golang.org/x/sys/windows"
)

const (
	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	wsTabStop     = 0x00010000
	wsExEditEdge  = 0x00000200
	esAutoHScroll = 0x0080
	esNumber      = 0x2000
	buttonClass   = 0x0080
	editClass     = 0x0081
	staticClass   = 0x0082
)

// Dimensions are dialog units, scaled by Windows for the dialog font.
func setupDialog() []byte {
	const dialogStyle = 0x80c808c0 // WS_POPUP | WS_CAPTION | WS_SYSMENU | DS_CENTER | DS_SETFONT | DS_MODALFRAME
	items := []dialogItem{
		{0xffff, staticClass, 0, 0, 12, 12, 272, 9, "SSH-алиас или user@адрес"},
		{idSSHTarget, editClass, wsExEditEdge, wsTabStop | esAutoHScroll, 12, 24, 272, 14, ""},
		{0xffff, staticClass, 0, 0, 12, 47, 124, 9, "SSH-порт (пусто — из SSH)"},
		{0xffff, staticClass, 0, 0, 154, 47, 130, 9, "UDP-порт VPN"},
		{idSSHPort, editClass, wsExEditEdge, wsTabStop | esNumber, 12, 59, 130, 14, ""},
		{idVPNPort, editClass, wsExEditEdge, wsTabStop | esNumber, 154, 59, 130, 14, ""},
		{0xffff, staticClass, 0, 0, 12, 83, 272, 24, "Если OpenSSH запросит подтверждение, сверьте отпечаток ключа хоста. Пароль вводится в окне SSH."},
		{idStatus, staticClass, 0, 0, 12, 111, 272, 28, "Профиль сохранится в каталоге текущего пользователя Windows."},
		{idOK, buttonClass, 0, wsTabStop | 1, 12, 149, 75, 15, "Установить"},
		{idProfile, buttonClass, 0, wsTabStop, 94, 149, 107, 15, "Открыть папку профиля"},
		{idCancel, buttonClass, 0, wsTabStop, 210, 149, 74, 15, "Закрыть"},
	}
	var template dialogTemplate
	template.dword(dialogStyle)
	template.dword(0)
	template.words(uint16(len(items)), 0, 0, 296, 175, 0, 0)
	template.string("AdaptiveVPN — Настроить VPS")
	template.words(9)
	template.string("Segoe UI")
	for _, item := range items {
		if len(template)%4 != 0 {
			template.words(0)
		}
		template.dword(wsChild | wsVisible | item.style)
		template.dword(item.extended)
		template.words(item.x, item.y, item.width, item.height, item.id, 0xffff, item.class)
		template.string(item.text)
		template.words(0)
	}
	return template
}

type dialogItem struct {
	id, class           uint16
	extended, style     uint32
	x, y, width, height uint16
	text                string
}

type dialogTemplate []byte

func (t *dialogTemplate) dword(value uint32) {
	*t = binary.LittleEndian.AppendUint32(*t, value)
}

func (t *dialogTemplate) words(values ...uint16) {
	for _, value := range values {
		*t = binary.LittleEndian.AppendUint16(*t, value)
	}
}

func (t *dialogTemplate) string(value string) {
	t.words(windows.StringToUTF16(value)...)
}
