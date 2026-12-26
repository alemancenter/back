package repositories

import (
	"slices"
	"strings"

	"gorm.io/gorm"
)

const maxSearchTerms = 6

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// searchTerms splits a query into distinct words, escaped for LIKE.
func searchTerms(q string) []string {
	terms := []string{}
	for _, word := range strings.Fields(q) {
		word = likeEscaper.Replace(word)
		if !slices.Contains(terms, word) {
			terms = append(terms, word)
		}
		if len(terms) == maxSearchTerms {
			break
		}
	}
	return terms
}

// applyTitleSearch keeps rows whose title holds every word, in any order.
func applyTitleSearch(db *gorm.DB, q string) *gorm.DB {
	for _, term := range searchTerms(q) {
		db = db.Where("title LIKE ?", "%"+term+"%")
	}
	return db
}
