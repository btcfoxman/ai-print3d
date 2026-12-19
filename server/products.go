package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed products.json
var productsJSON json.RawMessage

type product struct {
	People, Height, Width, Depth, CNY, USD int
	SKU, ZH, EN                            string
}

var products = func() []product {
	var p []product
	if err := json.Unmarshal(productsJSON, &p); err != nil || len(p) != 6 {
		panic("Invalid product catalog")
	}
	for i, v := range p {
		if v.People != i+1 || v.SKU == "" || v.CNY <= 0 || v.USD <= 0 {
			panic("Invalid portrait product")
		}
	}
	return p
}()

func portrait(people int) product {
	return products[people-1]
}
func (p product) nameCN() string {
	return fmt.Sprintf("%s摆件 · %g cm 含刻字底座", p.ZH, float64(p.Height)/10)
}
func (p product) nameUS() string {
	return fmt.Sprintf("%s • %g cm custom sculpture", p.EN, float64(p.Height)/10)
}
func (p product) yuan() string {
	return fmt.Sprintf("%d.%02d", p.CNY/100, p.CNY%100)
}

func validPortraitCount(people, images int) bool {
	if people == 1 {
		return images >= 1 && images <= 3
	}
	return people >= 2 && people <= len(products) && (images == 1 || images == people)
}
func portraitComposition(people, images int) string {
	if people == 1 {
		return "Show exactly 1 person. All references show the same person."
	}
	ref := "Use all people in the single group photo."
	if images == people {
		ref = "Each reference panel is a different person, in reading order left to right then top to bottom. Ignore blank cells."
	}
	layout := "Arrange the figures close together in a shallow arc, each standing upright."
	if people == 6 {
		layout = "Use two staggered rows of three with shorter people in front and clear sightlines between heads."
	}
	return fmt.Sprintf("Show exactly %d distinct people. %s No duplicates or omissions. %s", people, ref, layout)
}
