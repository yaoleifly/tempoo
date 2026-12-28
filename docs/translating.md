# Translating Alma's UI

This page is for whoever adds or changes a string the user sees. It says
where the strings live, how a language is picked, what checks them, and
the Korean glossary. The glossary is magpie's (`docs/translating.md` in
yetone/magpie), with Alma's own terms added, so both apps say the same
word for the same thing.

## Where the words live

| App | Dictionary | Words outside it |
| --- | --- | --- |
| Desktop and browser Web UI | `shared/locales/<lang>.json`, copied into `desktop-native/internal/i18n/locales` by `desktop-native/scripts/sync-locales.sh` | Dates, notices and launch dialogs that branch on `i18n.Language()` in `desktop-native/internal/app` |
| iOS | `ios-native/Alma/Resources/<lang>.lproj`, `ios-native/AlmaWidgets/<lang>.lproj` | Small word tables in Swift (`Chat/HoldToTalk.swift`, `App/AlmaIntents.swift`, `App/NotifyPrefs.swift`) |
| Android | `assets/l10n/ko.strings` (a copy of iOS's `Localizable.strings`), `assets/l10n/ko.android.strings` (what only Android says), `res/values-ko`; `zh-Hans.*` and `values-zh`, `zh-Hant.*` and `values-b+zh+Hant` in the same way | Word tables in Kotlin (`LeadL`, `SwarmL`, `LegionL`, `ShortcutWords`, `HoldToTalk.Words`, `ReplyStep`); their Traditional Chinese is in `assets/l10n/zh-Hant.inline.strings`, keyed by the Simplified |
| Backend | None | `server-go` and its TypeScript twin in `electron/`: push notices, picker labels, tool step summaries, launch dialogs |

- English is the source. A desktop key missing from a language falls back
  to English; a mobile string is its own key, in English.
- Keep every `{{name}}` of a desktop string, every `%@` and `%lld` of a
  mobile one (`%1$lld` when the order changes), and every `${name}` of a
  Shortcuts phrase.
- Chinese, Japanese and Korean have no plural. Korean still says both
  `_one` and `_other`, with the same words, because a caller asks for
  `_one` by name.
- A change that adds an English string adds the languages its author can
  write well. The rest stay English until someone translates them.

## What checks them

- `cd desktop-native && go test ./internal/i18n`: the copies are in sync,
  and Korean keeps the placeholders of the English.
- `cd android-native && ./gradlew :app:testDebugUnitTest --tests '*L10n*'`:
  Korean keeps the slots of each string, and Android's copy of iOS's file
  is the same. Traditional Chinese has no string Simplified lacks; one it
  doesn't have yet reads in Simplified on Android, in English on iOS.

## Korean (ko)

### Style

- Sentences use 해요체: 저장했어요, 연결할 수 없어요, 다시 시도해 주세요,
  삭제할까요?
- Buttons, menu items, tabs, titles and column heads are noun phrases
  with no sentence ending: 저장, 삭제, 복사, 다시 시도.
- A short state may end in 됨 or 중: 연결됨, 일시 중지됨, 쿨다운 중.
- A sort option, and the title of a list ranked by it, ends in 순: 인기순,
  좋아요순, 최신순, written solid after a noun and spaced after a verb
  phrase (많이 쓰는 순).
- A message after an action is a sentence: 복사했어요, 저장했어요. A
  button or badge that shows the state uses 됨: 복사됨.
- Write Korean word order, not the English one. Leave out what Korean
  leaves out: 당신, 귀하, a pronoun for the user, and 의, 에 대한, 을 통해
  or 에 의해 where plain Korean doesn't need them.
- Say what the English says. Add nothing and drop nothing.
- A tier, mode or plan name that a vendor shows in its own product stays
  as the vendor writes it: Fast, Ultrafast, Pro, Max.
- A word the code says beside the dictionaries (a notice, a date, a word
  table) is the dictionary's word for the same English.

### English terms

Alma's Korean is written the way Korean developers talk. A term they say
in English at work stays in English, because its dictionary translation
is a word they would have to translate back. A term that has a Korean word
or spelling they do say (저장, 병합, 툴, 플러그인) uses it.

These terms stay in English: Provider, Vendor, Hook, Webhook, Request,
Turn, Reasoning, Thinking, Effort and its levels, Skill, Pin, Relay,
Endpoint, Upstream, Subagent, Instructions, Status line, Pane, Composer,
Steer, Goal, Loop, Kill, Outputs, Inbox, Worker, Coordinator.

Alma's own feature names stay in English as well, written as the English
writes them: Lead, Legion, Swarm, Crew, Crystal, Activity Recorder,
Appshot, Herdr (`herdr` for the program).

- Capitalize one only in a menu, title, tab, button or column head, and
  there wherever it sits: `Provider`, `새 Provider 추가`. In a
  sentence it is lower case: `provider를 추가하세요`.
- No English plural: `Providers` is `Provider`; `3 providers` is
  `provider 3개`. `Instructions` is the one that stays plural.
- A particle follows how the term sounds in Korean. The sound only picks
  the particle; the term is always written in English:

  | Term | Sounds like | Particles |
  | --- | --- | --- |
  | provider | 프로바이더 | 를, 가, 는, 로 |
  | vendor | 벤더 | 를, 가, 는, 로 |
  | hook | 훅 | 을, 이, 은, 으로 |
  | webhook | 웹훅 | 을, 이, 은, 으로 |
  | request | 리퀘스트 | 를, 가, 는, 로 |
  | turn | 턴 | 을, 이, 은, 으로 |
  | reasoning | 리즈닝 | 을, 이, 은, 으로 |
  | thinking | 씽킹 | 을, 이, 은, 으로 |
  | effort | 에포트 | 를, 가, 는, 로 |
  | skill | 스킬 | 을, 이, 은, 로 |
  | pin | 핀 | 을, 이, 은, 으로 |
  | relay | 릴레이 | 를, 가, 는, 로 |
  | endpoint | 엔드포인트 | 를, 가, 는, 로 |
  | upstream | 업스트림 | 을, 이, 은, 으로 |
  | subagent | 서브에이전트 | 를, 가, 는, 로 |
  | instructions | 인스트럭션스 | 를, 가, 는, 로 |
  | status line | 스테이터스 라인 | 을, 이, 은, 으로 |
  | pane | 페인 | 을, 이, 은, 으로 |
  | composer | 컴포저 | 를, 가, 는, 로 |
  | steer | 스티어 | 를, 가, 는, 로 |
  | goal | 골 | 을, 이, 은, 로 |
  | loop | 루프 | 를, 가, 는, 로 |
  | kill | 킬 | 을, 이, 은, 로 |
  | outputs | 아웃풋스 | 를, 가, 는, 로 |
  | crystal | 크리스털 | 을, 이, 은, 로 |
  | lead | 리드 | 를, 가, 는, 로 |
  | swarm | 스웜 | 을, 이, 은, 으로 |
  | crew | 크루 | 를, 가, 는, 로 |
  | herdr | 허더 | 를, 가, 는, 로 |

### Placeholders

Keep every placeholder. A particle can't see what a
placeholder becomes, so write the sentence so none is needed right after
it (`{{name}} 항목을`, `{{agent}}에서`, `출처: {{agent}}`, `v{{to}} 버전으로`).
Use `(이)가`, `을(를)` or `(으)로` only when no other order reads
naturally.

A product or vendor name takes the particle its Korean sound needs:
GitHub가 (깃허브), Anthropic이 (앤트로픽), Google로 (구글).

### Numbers and punctuation

- A counter follows its number with no space: 5분, 3개, 2시간.
  `{{count}} accounts` is `계정 {{count}}개`.
- Punctuation is ASCII: `. , ? ! : ( )`. Never 「」, 『』 or full-width
  marks.

### Common words

| English | Korean |
| --- | --- |
| Add | 추가 |
| Remove (from a list) | 제거 |
| Delete (for good) | 삭제 |
| Edit | 편집 |
| Rename | 이름 변경 |
| Save | 저장 |
| Cancel | 취소 |
| Close | 닫기 |
| Open | 열기 |
| Copy, Copied | 복사, 복사됨 |
| Done | 완료 |
| OK | 확인 |
| Apply | 적용 |
| Retry, Try again | 다시 시도 |
| Undo | 되돌리기 |
| Refresh | 새로 고침 |
| Show, Hide | 표시, 숨기기 |
| Turn on, Turn off | 켜기, 끄기 |
| On, Off | 켬, 끔 |
| Import, Bring in | 가져오기 |
| Export | 내보내기 |
| Install, Update | 설치, 업데이트 |
| Default | 기본값 |
| Learn more | 자세히 알아보기 |
| Loading… | 불러오는 중… |

### Terminology

The first table is magpie's. The second is Alma's own.

| Concept | Source term | Korean | Notes | Never use |
| --- | --- | --- | --- | --- |
| A model service the user adds | provider | Provider / provider | | 공급자, 제공업체, 프로바이더 |
| The company behind it | vendor | Vendor / vendor | | 공급업체, 벤더 |
| A script an agent runs at a point | hook | Hook / hook | | 훅, 후크 |
| A paid account such as Claude Pro | subscription | 구독 | | |
| Its tier | plan | 플랜 | | 요금제 |
| How much was used | usage | 사용량 | | |
| A vendor's usage period | window | 사용량, 사용량 기간 | `5h window` 5시간 사용량, `weekly window` 주간 사용량, `an account's window` 계정의 사용량 기간. An app window is 창; the context window is 컨텍스트 윈도우. | 윈도우 (for usage) |
| A limit a key or vendor sets | limit | 제한 | rate limit: 속도 제한 | 한도 (it is the allowance's word) |
| What is left (Quotas) | quota | 할당량 | | |
| Usage starting again | reset | 초기화 | | 재설정 |
| | credits | 크레딧 | | |
| | balance | 잔액 | | |
| | gateway | 게이트웨이 | | |
| | agent | 에이전트 | | |
| | session | 세션 | | |
| | account | 계정 | | |
| | API key | API 키 | | |
| Signing in, and a saved sign-in | sign in, sign-in | 로그인 | sign out: 로그아웃 | 사인인 |
| | computer | 컴퓨터 | this computer: 이 컴퓨터 | 기기 |
| | routing | 라우팅 | | |
| | group | 그룹 | | |
| One model or account in a group | member | 멤버 | | 구성원 |
| What is used when the first fails | fallback | 대체 | `goes to a fallback`: 대체 항목으로 가요; `never a fallback`: 대체용으로 쓰지 않음 | 폴백, 대체로 (it reads as "mostly") |
| Requests waiting their turn | queue | 큐 | | 대기열 |
| | relay | Relay / relay | | 릴레이, 중계 |
| | proxy | 프록시 | | |
| | endpoint | Endpoint / endpoint | | 엔드포인트 |
| | model | 모델 | | |
| | conversation | 대화 | | |
| One request and its reply | turn | Turn / turn | | 턴, 차례 |
| An API request | request | Request / request | | 요청, 리퀘스트 |
| One call in the usage history | call | 호출 | | |
| | token | 토큰 | | |
| | prompt | 프롬프트 | | |
| | cache | 캐시 | cache write: 캐시 쓰기; cache read: 캐시 읽기; cache hit: 캐시 적중 | |
| | context window | 컨텍스트 윈도우 | | 컨텍스트 창 |
| Shortening a long conversation | compaction, compact | 컴팩션 | | 압축 |
| | reasoning | Reasoning / reasoning | | 추론, 리즈닝 |
| Claude's thinking blocks | thinking | Thinking / thinking | | 사고, 생각, 씽킹 |
| A reasoning level | effort | Effort / effort | | 노력 수준, 추론 강도, 에포트 |
| | harness | 하네스 | | |
| | library | 라이브러리 | | |
| | skill | Skill / skill | | 스킬, 기술 |
| | plugin | 플러그인 | A command keeps its word: `omp plugin uninstall` | Plugin |
| | MCP server | MCP 서버 | | |
| Ending a token or key for good | revoke, revoked | 폐기 | A sign-in a vendor ended: 무효화 | 취소 |
| | profile | 프로필 | | |
| | share | 공유 | | |
| | sync | 동기화 | | |
| | pin | Pin / pin | unpin: pin 해제 | 고정, 핀 |
| | pause, resume | 일시 중지, 재개 | | |
| The tray or menu bar icon and menu | tray | 트레이 | | |
| | Settings | 설정 | | |
| The Artifacts feature | Artifacts | 아티팩트 | | |
| What a server, provider or vendor sends back | answer, reply | 응답 | `HTTP 500 answered`: HTTP 500 응답 | 답변 |
| What a model says back to a prompt | answer, reply | 답변 | How fast it answered, its status code or its connection is 응답. | 응답 |
| | restart | 재시작 | | 다시 시작 |
| Moving to another account or model | switch | 전환 | | |
| Checking a box | tick, untick | 선택, 선택 해제 | | 체크 |
| | access | 접근 | access token: 액세스 토큰 | |
| An agent another agent starts | subagent | Subagent / subagent | | 서브에이전트, 하위 에이전트 |
| What a model can call | tool | 툴 | tool call: 툴콜 | 도구 |
| | command | 명령 | | 명령어 |
| Standing directions an agent reads (CLAUDE.md, AGENTS.md) | instructions | Instructions / instructions | | 지침, 지시문, 지시사항 |
| What an agent keeps between conversations | memory | 메모리 | | 기억 |
| | chat | 채팅 | | |
| An agent's settings and its settings file | config | 설정 | | |
| The line under Claude Code's prompt (statusLine) | status line | Status line / status line | | 상태 표시줄, 상태줄 |
| Money spent | spend, spent | 비용 | | 지출 |
| What a model or call costs per unit | price | 단가 | | 가격, 요금 |
| Where a request is sent on to | upstream | Upstream / upstream | | 업스트림, 상위 서버 |
| The bar at the top of a Mac's screen | menu bar | 메뉴 바 | | 메뉴 막대 |
| An address another service calls | webhook | Webhook / webhook | | 웹훅, 웹후크 |

| Concept | Source term | Korean | Notes | Never use |
| --- | --- | --- | --- | --- |
| A chat the user opens, renames or deletes, whatever the English calls it | chat, thread, conversation | 채팅 | The id stays 스레드 ID. A Lead's threads, and Slack's or Discord's, are 스레드. | 쓰레드 |
| What was said in one | conversation | 대화 | | |
| | Side chat, Quick Chat | 사이드챗, 퀵챗 | | 사이드 채팅, 빠른 채팅 |
| | Lead | Lead / lead | `the lead splits it`: lead가 나눠요 | 리드 |
| Herdr's and an editor's | workspace, tab, pane | 워크스페이스, 탭, Pane | A chat opened as a split: 분할 창 | 패널, 페인 (for a pane) |
| A part of a window | panel, sidebar | 패널, 사이드바 | | |
| Where a message is written | composer, message box | Composer | | 입력창 |
| | worktree, branch, commit | 워크트리, 브랜치, 커밋 | | |
| | merge, push, pull, stage, stash | 병합, 푸시, 풀, 스테이징, 스태시 | | |
| | pull request, PR | PR | `pull request` in full stays English | |
| | fork, rewind | 분기, 되돌리기 | `Rewind to here`: 여기로 되돌리기. A chat goes 이전 메시지로 되돌리기. Undo is 되돌리기 too. | 포크, 되감기 |
| | diff, repository | diff, 저장소 | | |
| Putting a message into the running turn | steer | Steer | verb: 답변을 steer해요 | 끼어들기 |
| Leaving a message for the next turn | queue | 큐에 추가 | | |
| | mission | 미션 | | |
| Thinking levels, of a model or a run | Minimal, Low, Medium, High, Extra high, Max | Minimal, Low, Medium, High, XHigh, Max | low effort: Low effort | 최소, 낮음, 중간, 높음, 최대 |
| Swarm's roles | worker, coordinator | Worker, Coordinator | | 워커, 코디네이터 |
| Ending an agent at once | kill, killed | Kill, Kill됨 | Force Quit: 강제 종료. Killing a shell: 종료, 중지함 | |
| | specialist | 전문 에이전트 | | 전문가 |
| Work a chat gave to an agent | dispatched, delegated | 위임한 작업 | | 맡긴 작업 |
| Where chats and mail wait | Inbox | Inbox | The user's own mail inbox: 받은 편지함 | |
| | picture-in-picture | PIP | | 화면 속 화면 |
| | incognito | 시크릿 모드 | | |
| | time clue | 시간 단서 | | |
| | label | 라벨 | | 레이블 |
| | tool model | 툴 모델 | | |
| A post in a channel or on a board | post | 게시물 | | |
| Giving work to another agent, model or computer | handoff, hand off | 넘기기 | Say where it goes: 다른 에이전트로 넘기기, 다른 기기로 넘기기, 이 컴퓨터로 넘겨받기. 넘김 alone only where the row already shows both ends. | 핸드오프 |
| The goal and loop modes | goal, loop | Goal, Loop | A goal in plain prose, and Legion's objectives: 목표 | 루프 |
| | routine | 루틴 | | |
| | bot, room, DM | 봇, 룸, DM | `Bots & Rooms`: 봇과 룸 | 방 |
| | board, card | 보드, 카드 | | |
| | prompt app | 프롬프트 앱 | | |
| What a task made | outputs | Outputs | deliverable: 결과물. What a command prints: 출력 | 산출물 |
| | reference, mention | 레퍼런스, 멘션 | verb: 레퍼런스로 추가, 레퍼런스로 넣기 | |
| | Activity Recorder | Activity Recorder | `Start recording`: 기록 시작. A voice is 녹음, a screen is 녹화. | |
| | digest, report | 요약, 보고서 | | |
| | capture, screenshot | 캡처, 스크린샷 | | |
| A picture of the frontmost window sent to Alma | appshot | Appshot | | |
| | Read Aloud | 음성으로 듣기 | read out: 음성으로 들려줘요 | 소리 내어 읽기 |
| | voice input, dictation, voice chat | 음성 입력, 받아쓰기, 음성 채팅 | | |
| | Live Translate | 실시간 번역 | | |
| Reaching a computer from elsewhere | Remote Access | 원격 접속 | | 원격 접근 |
| | pair, pairing, host | 페어링, 호스트 | | |
| | phone, device | 휴대폰, 기기 | | |
| | channel, connector | 채널, 커넥터 | | |
| | scheduled task | 예약 작업 | | |
| | snooze, snoozed | 미루기, 미뤄 둠 | Back from snooze: 미루기 끝남 | 스누즈 |
| | archive, unarchive, trash | 아카이브, 아카이브 해제, 휴지통 | Keeping a file or a key: 보관 | |
| | permission, approval | 권한, 승인 | Approve 승인, Allow 허용, Deny and Decline 거부 | |
| | allowlist, whitelist | 화이트리스트 | | 허용 목록 |
| | persona | 페르소나 | | |
| | command palette | 명령 팔레트 | | |
| macOS permissions, as System Settings writes them | Accessibility, Screen Recording, Full Disk Access | 손쉬운 사용, 화면 기록, 전체 디스크 접근 권한 | | 접근성, 화면 녹화 |
| | editor, placeholder, daemon, threshold | 편집기, 플레이스홀더, 데몬, 임곗값 | | 에디터, 임계값 |
| | keybinding, shortcut | 단축키 | Apple's Shortcuts app is 단축어 | |
| | Color Scheme, theme | 색상 테마, 테마 | Light 라이트, Dark 다크 | |
| Apple's names | Home Screen, Lock Screen, Live Activity, widget | 홈 화면, 잠금 화면, 실시간 현황, 위젯 | | |
| Crystals (`crystal.*`) | crystal, crystallize | Crystal, Crystal로 만들기 | seed 시드, nucleus 핵, dormant 휴면, backpack 배낭, slot 슬롯, appellation 호칭, formal 정식, candidate 후보 | 크리스털, 결정 (it reads as "decision") |
| Legion (`legion.*`) | squad, barracks, base, roster | 스쿼드, 배럭, 기지, 명부 | operation 작전, deploy 투입, briefing 브리핑, debrief 결과 보고, commander 커맨더, scout 스카우트 (what it does: 정찰), unit 대원, callsign 호출 부호 | 분대, 막사, 출동, 정찰병, 지휘관 |
| Its ranks | Recruit … Colonel | 신병, 상병, 중사, 소위, 중위, 대위, 소령, 대령 | In the English order | |

### States

| English | Korean |
| --- | --- |
| Working, Running | 작업 중, 실행 중 |
| Thinking (what an agent or bot is doing) | 생각 중 |
| Waiting, Pending | 대기 중 |
| Idle | 유휴 |
| Settled | 정리됨 |
| Needs you, Needs your input | 입력 필요 |
| Done, Completed | 완료 |
| Failed, Stopped, Cancelled | 실패, 중지됨, 취소됨 |
| Connected, Disconnected | 연결됨, 연결 끊김 |
| Enabled, Disabled | 활성화됨, 비활성화됨 |
| just now, `{{n}}m ago` | 방금, {{n}}분 전 |

### Set phrases

| English | Korean |
| --- | --- |
| Failed to save, Couldn't save | 저장하지 못했어요 |
| Are you sure you want to delete this chat? | 이 채팅을 삭제할까요? |
| This cannot be undone. | 되돌릴 수 없어요. |
| Please try again. | 다시 시도해 주세요. |
| No chats yet | 아직 채팅이 없어요 |
| No results found | 결과가 없어요 |
| Search chats… | 채팅 검색… |
| e.g. | 예: |
| (optional) | (선택) |
| Check for updates | 업데이트 확인 |

## KEEP rules

- `Alma` stays as it is; `magpie` is always lower case.
- Product, company, vendor and model names stay as they are (Claude
  Code, Codex, ChatGPT, Gemini CLI, OpenRouter, DeepSeek).
- Commands, flags, file names, paths, environment names, URLs, keyboard
  shortcuts and code stay as they are.
- Symbols stay where the English has them: `↗`, `…`, `›`, `·`, `→`,
  `—`, and emoji.
