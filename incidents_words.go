package main

// The framing of `apps servers incidents` in the five languages (translated with the qwen tool). `--lang` picks the API text AND this framing;
// without it the output is English. Any other language falls back to English.
var incidentWords = map[string]map[string]string{
	"en": {
		"none":       "No incidents.",
		"h_incident": "INCIDENT",
		"h_status":   "STATUS",
		"h_paused":   "ORDERS PAUSED",
		"h_started":  "STARTED",
		"yes":        "yes",
		"no":         "no",
		"paused":     "New orders, resizes and moves here are paused. Servers and data that already exist are not affected.",
		"mine":       "Your team has a resource here.",
		"notmine":    "Your team has nothing here.",
		"since":      "since",
		"resolved":   "resolved",
	},
	"de": {
		"none":       "Keine Vorfälle.",
		"h_incident": "VORFALL",
		"h_status":   "STATUS",
		"h_paused":   "BESTELLUNGEN PAUSIERT",
		"h_started":  "GESTARTET",
		"yes":        "ja",
		"no":         "nein",
		"paused":     "Neue Bestellungen, Größenänderungen und Verschiebungen sind hier pausiert. Bereits vorhandene Server und Daten sind nicht betroffen.",
		"mine":       "Dein Team hat eine Ressource hier.",
		"notmine":    "Dein Team hat hier nichts.",
		"since":      "seit",
		"resolved":   "gelöst",
	},
	"fr": {
		"none":       "Aucun incident.",
		"h_incident": "INCIDENT",
		"h_status":   "STATUT",
		"h_paused":   "COMMANDES SUSPENDUES",
		"h_started":  "DÉMARRÉ",
		"yes":        "oui",
		"no":         "non",
		"paused":     "Les nouvelles commandes, les redimensionnements et les déplacements sont suspendus ici. Les serveurs et les données existants ne sont pas affectés.",
		"mine":       "Votre équipe dispose d'une ressource ici.",
		"notmine":    "Votre équipe n'a rien ici.",
		"since":      "depuis",
		"resolved":   "résolu",
	},
	"es": {
		"none":       "Sin incidentes.",
		"h_incident": "INCIDENTE",
		"h_status":   "ESTADO",
		"h_paused":   "PEDIDOS EN PAUSA",
		"h_started":  "INICIADO",
		"yes":        "sí",
		"no":         "no",
		"paused":     "Los nuevos pedidos, cambios de tamaño y movimientos aquí están en pausa. Los servidores y datos que ya existen no se ven afectados.",
		"mine":       "Tu equipo tiene un recurso aquí.",
		"notmine":    "Tu equipo no tiene nada aquí.",
		"since":      "desde",
		"resolved":   "resuelto",
	},
	"fi": {
		"none":       "Ei tapahtumia.",
		"h_incident": "TAPAHTUMA",
		"h_status":   "TILA",
		"h_paused":   "TILAUSET PYSÄYTETTY",
		"h_started":  "KÄYNNISTETTY",
		"yes":        "kyllä",
		"no":         "ei",
		"paused":     "Uudet tilaukset, koon muuttamiset ja siirrot täällä on keskeytetty. Olemassa olevat palvelimet ja data eivät ole vaikuttaneita.",
		"mine":       "Tiimilläsi on resurssi täällä.",
		"notmine":    "Tiimilläsi ei ole mitään täällä.",
		"since":      "alkaen",
		"resolved":   "ratkaistu",
	},
}

func incidentWord(lang, key string) string {
	if m, ok := incidentWords[lang]; ok {
		if v, ok := m[key]; ok {
			return v
		}
	}
	return incidentWords["en"][key]
}
