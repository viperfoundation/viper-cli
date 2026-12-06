package main

// UI language: English by default, Russian when chosen (Settings tab, /settings, -lang ru). One tiny table: tr(english)
// returns the Russian text when the UI is Russian and the table has it, else the English text, so a missing entry
// can never show a blank. Text sent to the model (prompts, read_chat lines, the knowledge rule) is not UI and never goes through tr.
// The choice is saved in viper_settings.json next to the chats (not secret, 0600); -temp keeps it in memory only.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
)

const settingsFile = "viper_settings.json"

// settingsPath is where the language is saved ("" = -temp: memory only).
var settingsPath = settingsFile

var uiRU atomic.Bool

func tr(en string) string {
	if uiRU.Load() {
		if ru, ok := ruTable[en]; ok {
			return ru
		}
	}
	return en
}

type settings struct {
	Language string `json:"language"` // "en" (default) | "ru"
}

// parseLang accepts en|ru (also english, russian); "" is the default, English.
func parseLang(s string) (ru bool, err error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "en", "english":
		return false, nil
	case "ru", "russian":
		return true, nil
	}
	return false, fmt.Errorf("-lang %q: want en or ru", s)
}

func loadSettings(path string) settings {
	var s settings
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(b, &s)
		}
	}
	return s
}

func saveSettings(path string, s settings) error {
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// initLang sets the UI language at start: the -lang flag if given, else the saved choice (a damaged file = English).
func initLang(flagVal, path string) error {
	if flagVal != "" {
		ru, err := parseLang(flagVal)
		if err == nil {
			uiRU.Store(ru)
		}
		return err
	}
	ru, _ := parseLang(loadSettings(path).Language)
	uiRU.Store(ru)
	return nil
}

// setLang switches at once and saves; the media lines already stored in chats are redrawn in the new language.
func (m *tuiModel) setLang(ru bool) {
	uiRU.Store(ru)
	s := settings{Language: "en"}
	if ru {
		s.Language = "ru"
	}
	if err := saveSettings(settingsPath, s); err != nil {
		m.flash = "settings not saved: " + err.Error()
	}
	for i := range m.st.Messages {
		if x := &m.st.Messages[i]; x.Media != nil {
			x.Text = x.Media.line()
		}
	}
	m.save()
}

// ruTable: English UI text -> Russian.
var ruTable = map[string]string{
	"● relay online": "● релей в сети", "connecting": "подключаюсь", "reconnecting": "переподключаюсь", "  you ": "  вы ", "relay ": "релей ",
	// screens, flashes, hints (added with the voice/AI header pass)
	"Message":                 "Сообщение",
	" n new  d del  r rename": " n новый  d удалить  r имя",
	"local model · nothing leaves this computer": "локальная модель · ничего не покидает этот компьютер",
	"Saved Messages":    "Избранное",
	"notes to yourself": "заметки для себя",
	"You: ":             "Вы: ",
	"Saved Messages: notes to yourself, encrypted to your own key.":    "Избранное: заметки для себя, зашифрованные вашим ключом.",
	"No messages here yet. Type below and press Enter.":                "Сообщений пока нет. Введите текст ниже и нажмите Enter.",
	"Your account is a key. Ctrl+N starts a chat with a friend's key.": "Ваш аккаунт это ключ. Ctrl+N начинает чат по ключу друга.",
	"your notes, encrypted to your own key":                            "ваши заметки, зашифрованные вашим ключом",
	"online":                                                           "в сети",
	"thinking…":                                                        "думаю…",
	"[e2e] encrypted end to end · the relay only carries ciphertext":   "[e2e] сквозное шифрование · релей передаёт только шифртекст",
	" ! not sent":             " ! не отправлено",
	"not sent: ":              "не отправлено: ",
	" + Ctrl+N  new chat":     " + Ctrl+N  новый чат",
	"public key or @username": "публичный ключ или @username",
	"New chat":                "Новый чат",
	"Local model on %s (%s). Nothing leaves this computer.":         "Локальная модель на %s (%s). Ничего не покидает этот компьютер.",
	" /model picks the model.":                                      " /model выбирает модель.",
	"still answering the last question":                             "ещё отвечаю на прошлый вопрос",
	"AI Chat: ":                                                     "ИИ-чат: ",
	"Conversation deleted":                                          "Разговор удалён",
	"Conversation kept":                                             "Разговор сохранён",
	"Downloading Whisper (speech model, once)":                      "Скачиваю Whisper (модель речи, один раз)",
	"Loading Whisper…":                                              "Загружаю Whisper…",
	"the first time macOS prepares it for this chip: a few minutes": "в первый раз macOS готовит её под этот чип: несколько минут",
	"Listening…":                                                    "Слушаю…",
	"speak; a pause sends it · Enter sends now":                     "говорите; пауза отправит · Enter отправит сразу",
	"Thinking…":                                                     "Думаю…",
	"Checking what I heard…":                                        "Проверяю, что услышал…",
	"you: ":                                                         "вы: ",
	"Speaking…":                                                     "Говорю…",
	"Enter interrupts":                                              "Enter прерывает",
	"Voice stopped":                                                 "Голос остановлен",
	" · Enter retries":                                              " · Enter повторит",
	"Esc leaves voice mode · audio stays on this Mac":               "Esc выход из голосового режима · звук остаётся на этом Mac",
	"Whisper download: ":                                            "Загрузка Whisper: ",
	"Needs %s free, %s available":                                   "Нужно %s свободно, доступно %s",
	"voice needs the macOS build with local models (make build-native)": "голос требует сборку для macOS с локальными моделями (make build-native)",
	"say \"да\" / \"yes\" or press y to send · \"нет\" or n cancels":    "скажите \"да\" / \"yes\" или нажмите y, чтобы отправить · \"нет\" или n отменяет",
	"Bluetooth: disconnected from ":                                     "Bluetooth: отключено от ",
	"Bluetooth: asked ":                                                 "Bluetooth: запрос связи к ",
	" for a link; they have to tap Allow (up to 60 s)":                  ": нужно нажать Разрешить (до 60 с)",
	"↑↓ choose · Enter connect / disconnect · Esc close":                "↑↓ выбор · Enter подключить / отключить · Esc закрыть",
	"Nearby":    "Рядом",
	"Esc close": "Esc закрыть",
	"Nobody in range. They must be visible (Settings, Visible to people nearby).": "Никого в зоне связи. Люди должны быть видимы (Настройки, видимость для людей рядом).",
	"Kept":                         "Оставлено",
	"Cancelled":                    "Отменено",
	"Select messages first: Space": "Сначала выберите сообщения: Пробел",
	"Nothing to forward":           "Нечего пересылать",
	"Forwarded":                    "Переслано",
	"AI Chat is local; open it and type to ask the model": "ИИ-чат локальный; откройте его и напишите вопрос модели",
	"not connected to the relay yet: the message waits":   "нет связи с релеем: сообщение ждёт",
	"Deleted for me": "Удалено у меня",
	"copy failed; select the text with the mouse": "не удалось скопировать; выделите текст мышью",
	"Copied":       "Скопировано",
	" ✎ editing: ": " ✎ правка: ",
	"You":          "Вы",
	"select: ↑↓ move · Enter actions · Esc back":                                            "выбор: ↑↓ ход · Enter действия · Esc назад",
	"↑ ↓ move · Enter actions (Reply, Forward, Copy…) · Esc back":                           "↑ ↓ ход · Enter действия (Ответить, Переслать, Копировать…) · Esc назад",
	"Enter forward · Esc cancel":                                                            "Enter переслать · Esc отмена",
	"Delete %d message(s) for me? Only on this computer. y confirms, any other key cancels": "Удалить сообщений: %d, только у меня? Только на этом компьютере. y подтверждает, любая другая клавиша отменяет",
	"%d selected · Space pick · f forward · c copy · d delete · Esc exit":                   "выбрано: %d · Пробел отметить · f переслать · c копировать · d удалить · Esc выход",
	"copy failed; select the key with the mouse":                                            "не удалось скопировать; выделите ключ мышью",
	"Your public key is copied":                                                             "Ваш публичный ключ скопирован",
	"Username saved":                                                                        "Имя пользователя сохранено",
	"Username removed":                                                                      "Имя пользователя удалено",
	"amount in TON, e.g. 0.1":                                                               "сумма в TON, например 0.1",
	"recipient: public key (64 hex) or TON address":                                         "получатель: публичный ключ (64 hex) или адрес TON",
	"copy failed; select the address with the mouse":                                        "не удалось скопировать; выделите адрес мышью",
	"Wallet address is copied":                                                              "Адрес кошелька скопирован",
	"Their wallet address is copied":                                                        "Адрес их кошелька скопирован",
	"The wallet is not available in this session.":                                          "Кошелёк недоступен в этой сессии.",
	"Esc back to Chats":                                                                     "Esc назад к чатам",
	"  refreshing…":                                                                         "  обновляю…",
	"Network        ":                                                                       "Сеть            ",
	"Address        ":                                                                       "Адрес           ",
	"error":                                                                                 "ошибка",
	"Press y to confirm. Any other key cancels.":                                            "Нажмите y для подтверждения. Любая другая клавиша отменяет.",
	"Activate sends a small amount to the first bouncer (it is returned).":                  "Активация отправляет малую сумму на первый bouncer (она возвращается).",
	"Tab/Enter complete · ↑↓ choose":                                                        "Tab/Enter дополнить · ↑↓ выбор",
	"unknown command ":                                                                      "неизвестная команда ",
	" (type / to list them)":                                                                " (введите / для списка)",
	"no encrypted identity in -temp mode":                                                   "в режиме -temp нет зашифрованного ключа",
	"/p2p takes no key: it uses this chat's person":                                         "/p2p без ключа: берёт собеседника этого чата",
	"not connected to the relay yet":                                                        "нет связи с релеем",
	"P2P off for ":                                                                          "P2P выключен для ",
	"P2P: asking for a link to ":                                                            "P2P: запрос связи к ",
	"/contact takes a name, not a key: it uses this chat's person":                          "/contact принимает имя, не ключ: берёт собеседника этого чата",
	"Knowledge saved":                                                                       "Заметка сохранена",
	"Item deleted":                                                                          "Запись удалена",
	"Knowledge: ":                                                                           "Знания: ",
	"Tab next field · Enter save · Esc cancel":                                              "Tab следующее поле · Enter сохранить · Esc отмена",
	"Viper guides (a switched-off guide is never sent)":                                     "Руководства Viper (выключенное руководство не отправляется)",
	"My knowledge":                                                                          "Мои заметки",
	"Delete this item? y confirms, any other key cancels":                                   "Удалить запись? y подтверждает, любая другая клавиша отменяет",
	"message not found":                                                                     "сообщение не найдено",
	"no reactions in AI Chat":                                                               "в ИИ-чате нет реакций",
	"reactions need the relay":                                                              "реакциям нужен релей",
	"this message has no relay id, so it cannot be reacted to":                              "у сообщения нет id релея, реакцию поставить нельзя",
	"no message from them to react to":                                                      "нет сообщения от собеседника для реакции",
	"reaction not sent: ":                                                                   "реакция не отправлена: ",
	"React":                                                                                 "Реакция",
	"←/→ choose · Enter send · Esc close":                                                   "←/→ выбор · Enter отправить · Esc закрыть",
	"no model picker here":                                                                  "здесь нет выбора модели",
	"downloading this model: c cancels first":                                               "модель скачивается: сначала отмена на c",
	"nothing downloaded to delete":                                                          "нечего удалять",
	"delete failed: ":                                                                       "не удалось удалить: ",
	"a download is running: /model, then c cancels it":                                      "идёт загрузка: /model, затем c отменяет",
	"download cancelled":                                                                    "загрузка отменена",
	"download failed: ":                                                                     "загрузка не удалась: ",
	"Delete the downloaded files? y confirms, any other key cancels":                        "Удалить скачанные файлы? y подтверждает, любая другая клавиша отменяет",
	// media labels (media.go)
	"voice": "голосовое", "circle": "кружок", "video": "видео", "photo": "фото", "file": "файл", "Analysis: ": "Разбор: ",
	// tabs
	"Contacts": "Контакты", "Chats": "Чаты", "AI Chat": "ИИ-чат", "Wallet": "Кошелёк", "Profile": "Профиль", "Settings": "Настройки",
	// settings screen
	"Language": "Язык", "← → / Space / Enter / click: switch language · Esc back": "← → / Пробел / Enter / клик: сменить язык · Esc назад",
	"Saved in viper_settings.json next to the chats (-temp: this run only). -lang en|ru overrides for one run.": "Сохраняется в viper_settings.json рядом с чатами (-temp: только на этот запуск). -lang en|ru задаёт язык на один запуск.",
	// footers and hints
	"tabs": "вкладки", "↑↓ chats": "↑↓ чаты", "↑↓ conversations": "↑↓ разговоры",
	"Enter open/send · Tab focus · Ctrl+N new chat · Ctrl+P profile · Ctrl+W wallet · Ctrl+S settings · / commands · ? help · Ctrl+C quit": "Enter открыть/отправить · Tab фокус · Ctrl+N новый чат · Ctrl+P профиль · Ctrl+W кошелёк · Ctrl+S настройки · / команды · ? помощь · Ctrl+C выход",
	"u username · c copy key · w wallet · Esc back": "u имя · c копировать ключ · w кошелёк · Esc назад",
	"Enter save (empty removes) · Esc cancel":       "Enter сохранить (пусто удаляет) · Esc отмена",
	"saving…": "сохраняю…",
	" ↑↓ select · Enter open the chat · Ctrl+N add a contact":                        " ↑↓ выбор · Enter открыть чат · Ctrl+N добавить контакт",
	" No contacts yet. Ctrl+N: paste a public key or @username and name the person.": " Контактов пока нет. Ctrl+N: вставьте публичный ключ или @username и назовите человека.",
	"Public key  ": "Публичный ключ  ", "Wallet      ": "Кошелёк      ", "Network     ": "Сеть         ",
	"Anyone with the key can write to you. No phone, no email:":             "Любой, у кого есть ключ, может вам написать. Ни телефона, ни почты:",
	"your account is the key; the private half never leaves this computer.": "ваш аккаунт это ключ; закрытая часть не покидает этот компьютер.",
	// command palette help
	"guides on/off and your own knowledge items the model may use":                            "руководства вкл/выкл и ваши заметки, доступные модели",
	"choose the model (and download it from Hugging Face)":                                    "выбрать модель (и скачать с Hugging Face)",
	"talk to the model: Whisper listens, macOS speaks (on this Mac)":                          "говорить с моделью: слушает Whisper, говорит macOS (на этом Mac)",
	"open the Wallet window (Ctrl+W); /wallet send <amount> pays this chat's person":          "открыть кошелёк (Ctrl+W); /wallet send <сумма> платит собеседнику",
	"change the password of the encrypted key and chats":                                      "сменить пароль зашифрованного ключа и чатов",
	"Viper people in Bluetooth range: connect or disconnect":                                  "люди Viper в зоне Bluetooth: подключить или отключить",
	"record a voice message from the microphone: Enter sends, Esc cancels":                    "записать голосовое с микрофона: Enter отправляет, Esc отменяет",
	"play the selected (or newest) voice message, circle or video; Enter on it does the same": "воспроизвести выбранное (или последнее) голосовое, кружок или видео; Enter делает то же",
	"voice message or video to text (Whisper, on this Mac)":                                   "голосовое или видео в текст (Whisper, на этом Mac)",
	"transcript + a short analysis by the AI Chat model (opens in AI Chat)":                   "расшифровка + краткий разбор моделью ИИ-чата (откроется в ИИ-чате)",
	"toggle the direct P2P link with this person (green bubbles while it is up)":              "включить/выключить прямой P2P с этим человеком (зелёные пузыри, пока связь есть)",
	"toggle this person as a contact (removing asks y; messages stay)":                        "добавить/убрать человека из контактов (удаление спросит y; сообщения останутся)",
	"open Settings: language (English / Русский)":                                             "открыть настройки: язык (English / Русский)",
	// help card
	"Keys": "Клавиши", "previous / next chat": "предыдущий / следующий чат", "open the chat · send the message": "открыть чат · отправить сообщение",
	"switch between the chat list and the input":                                               "переключение список чатов / ввод",
	"from the input: ← to the chat list; from the list: → to the input":                        "из ввода: ← к списку; из списка: → к вводу",
	"back to the list · close a window":                                                        "назад к списку · закрыть окно",
	"scroll the chat":                                                                          "прокрутка чата",
	"new chat: paste a public key or @username; in a chat: name this person (save as contact)": "новый чат: вставьте публичный ключ или @username; в чате: назвать человека (сохранить контакт)",
	"tabs: Contacts, Chats, AI Chat, Wallet, Profile, Settings (digits where no text is typed; Alt+digit and Ctrl+←/→ anywhere)": "вкладки: Контакты, Чаты, ИИ-чат, Кошелёк, Профиль, Настройки (цифры, где не вводится текст; Alt+цифра и Ctrl+←/→ везде)",
	"my profile: show and copy my key; u sets my @username":                                                                      "мой профиль: показать и скопировать ключ; u задаёт @username",
	"react to their last message (empty input): pick an emoji; ←/→ and Enter":                                                    "реакция на их последнее сообщение (пустой ввод): выберите эмодзи; ←/→ и Enter",
	"wallet: balance, activate, send (asks y to confirm)":                                                                        "кошелёк: баланс, активация, отправка (спросит y)",
	"settings: language English / Русский":                                                                                       "настройки: язык English / Русский",
	"in a chat: commands list; Tab/Enter completes":                                                                              "в чате: список команд; Tab/Enter дополняет",
	"pay this chat's person (never sent as a message)":                                                                           "заплатить собеседнику (не отправляется как сообщение)",
	"toggle the direct P2P link with this chat's person (green bubbles while it is up)":                                          "включить/выключить прямой P2P с собеседником (зелёные пузыри, пока связь есть)",
	"toggle this chat's person as a contact (removing asks y; messages stay)":                                                    "добавить/убрать собеседника из контактов (удаление спросит y; сообщения останутся)",
	"record / play a voice message; Enter on a selected one plays it; /transcribe, /analyze":                                     "записать / воспроизвести голосовое; Enter на выбранном играет его; /transcribe, /analyze",
	"Mouse": "Мышь",
	"click a tab, chat, message (a voice message plays; click again stops), menu entry or [ y ] [ n ]; wheel scrolls. Shift+drag selects text (-no-mouse off)": "клик по вкладке, чату, сообщению (голосовое играет; ещё клик останавливает), пункту меню или [ y ] [ n ]; колесо прокручивает. Shift+перетаскивание выделяет текст (-no-mouse выключает мышь)",
	"this help (from the list)": "эта справка (из списка)", "quit": "выход",
	"For scripts and AI agents: viper-cli -plain (/msg, /history, /online, /wallet, /p2p, /password, exit).": "Для скриптов и ИИ-агентов: viper-cli -plain (/msg, /history, /online, /wallet, /p2p, /password, exit).",
}
