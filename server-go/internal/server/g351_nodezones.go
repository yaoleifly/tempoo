package server

// G351: the zone names Node gives. hostTimeZone answers what the child's
// Intl.DateTimeFormat().resolvedOptions().timeZone would, and V8 answers
// ICU's canonical id, not the IANA name: Asia/Kolkata is Asia/Calcutta,
// Europe/Kyiv is Europe/Kiev, Australia/ACT is Australia/Sydney. Before,
// the renamed zones Go knew of went to Node (a launch in India with a cron
// job started Node at once) and the links it did not know of were named
// as given, unlike Node. nodeZoneNames is every zone of the tz database
// (macOS's, under these areas and Etc) that Node names otherwise, as the
// bundled Node 22.23.4 and Node 24.24.0 answered with TZ set to it; every
// other zone of that shape Node names as given. Windows' windowsZones ids
// are already ICU's (only Etc/UTC is UTC).

import "github.com/yetone/alma/server-go/internal/lazyre"

// nodeZoneShape is a zone Go names for Node (else Node's): an area's zone,
// one level below too (America/Argentina/Salta), an Etc zone, or UTC.
var nodeZoneShape = lazyre.New(`^(Africa|America|Antarctica|Asia|Atlantic|Australia|Europe|Indian|Pacific)/[A-Za-z_-]+(/[A-Za-z_-]+)?$|^Etc/[A-Za-z0-9+-]+$|^UTC$`)

// nodeZoneNames maps a zone to the name Node gives it, where they differ.
var nodeZoneNames = map[string]string{
	"Africa/Asmara":                    "Africa/Asmera",
	"Africa/Timbuktu":                  "Africa/Bamako",
	"America/Argentina/Buenos_Aires":   "America/Buenos_Aires",
	"America/Argentina/Catamarca":      "America/Catamarca",
	"America/Argentina/ComodRivadavia": "America/Catamarca",
	"America/Argentina/Cordoba":        "America/Cordoba",
	"America/Argentina/Jujuy":          "America/Jujuy",
	"America/Argentina/Mendoza":        "America/Mendoza",
	"America/Atikokan":                 "America/Coral_Harbour",
	"America/Atka":                     "America/Adak",
	"America/Ensenada":                 "America/Tijuana",
	"America/Fort_Wayne":               "America/Indianapolis",
	"America/Indiana/Indianapolis":     "America/Indianapolis",
	"America/Kentucky/Louisville":      "America/Louisville",
	"America/Knox_IN":                  "America/Indiana/Knox",
	"America/Montreal":                 "America/Toronto",
	"America/Nipigon":                  "America/Toronto",
	"America/Nuuk":                     "America/Godthab",
	"America/Pangnirtung":              "America/Iqaluit",
	"America/Porto_Acre":               "America/Rio_Branco",
	"America/Rainy_River":              "America/Winnipeg",
	"America/Rosario":                  "America/Cordoba",
	"America/Santa_Isabel":             "America/Tijuana",
	"America/Shiprock":                 "America/Denver",
	"America/Thunder_Bay":              "America/Toronto",
	"America/Virgin":                   "America/St_Thomas",
	"America/Yellowknife":              "America/Edmonton",
	"Antarctica/South_Pole":            "Antarctica/McMurdo",
	"Asia/Ashkhabad":                   "Asia/Ashgabat",
	"Asia/Choibalsan":                  "Asia/Ulaanbaatar",
	"Asia/Chongqing":                   "Asia/Shanghai",
	"Asia/Chungking":                   "Asia/Shanghai",
	"Asia/Dacca":                       "Asia/Dhaka",
	"Asia/Harbin":                      "Asia/Shanghai",
	"Asia/Ho_Chi_Minh":                 "Asia/Saigon",
	"Asia/Istanbul":                    "Europe/Istanbul",
	"Asia/Kashgar":                     "Asia/Urumqi",
	"Asia/Kathmandu":                   "Asia/Katmandu",
	"Asia/Kolkata":                     "Asia/Calcutta",
	"Asia/Macao":                       "Asia/Macau",
	"Asia/Tel_Aviv":                    "Asia/Jerusalem",
	"Asia/Thimbu":                      "Asia/Thimphu",
	"Asia/Ujung_Pandang":               "Asia/Makassar",
	"Asia/Ulan_Bator":                  "Asia/Ulaanbaatar",
	"Asia/Yangon":                      "Asia/Rangoon",
	"Atlantic/Faroe":                   "Atlantic/Faeroe",
	"Atlantic/Jan_Mayen":               "Arctic/Longyearbyen",
	"Australia/ACT":                    "Australia/Sydney",
	"Australia/Canberra":               "Australia/Sydney",
	"Australia/Currie":                 "Australia/Hobart",
	"Australia/LHI":                    "Australia/Lord_Howe",
	"Australia/NSW":                    "Australia/Sydney",
	"Australia/North":                  "Australia/Darwin",
	"Australia/Queensland":             "Australia/Brisbane",
	"Australia/South":                  "Australia/Adelaide",
	"Australia/Tasmania":               "Australia/Hobart",
	"Australia/Victoria":               "Australia/Melbourne",
	"Australia/West":                   "Australia/Perth",
	"Australia/Yancowinna":             "Australia/Broken_Hill",
	"Etc/GMT":                          "UTC",
	"Etc/GMT+0":                        "UTC",
	"Etc/GMT-0":                        "UTC",
	"Etc/GMT0":                         "UTC",
	"Etc/Greenwich":                    "UTC",
	"Etc/UCT":                          "UTC",
	"Etc/UTC":                          "UTC",
	"Etc/Universal":                    "UTC",
	"Etc/Zulu":                         "UTC",
	"Europe/Belfast":                   "Europe/London",
	"Europe/Kyiv":                      "Europe/Kiev",
	"Europe/Nicosia":                   "Asia/Nicosia",
	"Europe/Tiraspol":                  "Europe/Chisinau",
	"Europe/Uzhgorod":                  "Europe/Kiev",
	"Europe/Zaporozhye":                "Europe/Kiev",
	"Pacific/Chuuk":                    "Pacific/Truk",
	"Pacific/Johnston":                 "Pacific/Honolulu",
	"Pacific/Kanton":                   "Pacific/Enderbury",
	"Pacific/Pohnpei":                  "Pacific/Ponape",
	"Pacific/Samoa":                    "Pacific/Pago_Pago",
	"Pacific/Yap":                      "Pacific/Truk",
}
