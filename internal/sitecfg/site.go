// Package sitecfg 读取宣传页配置（data/site.json）。
package sitecfg

import (
	"encoding/json"
	"os"
)

// Product 是货架上的一个商品。
type Product struct {
	Slug      string   `json:"slug"`
	Name      string   `json:"name"`
	Desc      string   `json:"desc"`
	Price     string   `json:"price"`
	Emoji     string   `json:"emoji"`
	Tone      string   `json:"tone"` // sky / peach / lemon / mint / lav / pink
	Tag       string   `json:"tag"`
	Image     string   `json:"image"`
	Materials []string `json:"materials"`
	Contain   bool     `json:"contain"`
}

// Service 是一个服务项。
type Service struct {
	Title string `json:"title"`
	Desc  string `json:"desc"`
	Price string `json:"price"`
}

// Case 是一个案例。
type Case struct {
	Image   string `json:"image"`
	Caption string `json:"caption"`
	Emoji   string `json:"emoji"`
}

// QA 是一条常见问题。
type QA struct {
	Q string `json:"q"`
	A string `json:"a"`
}

// Site 是宣传页的全部内容。
type Site struct {
	Name      string    `json:"name"`
	Tagline   string    `json:"tagline"`
	Intro     string    `json:"intro"`
	Phone     string    `json:"phone"`
	Wechat    string    `json:"wechat"`
	Address   string    `json:"address"`
	Hours     string    `json:"hours"`
	Hero      string    `json:"hero_image"`
	Mascot    string    `json:"mascot"`
	ServiceQQ string    `json:"service_qq"`
	Deco      []string  `json:"deco_images"`
	Services  []Service `json:"services"`
	Products  []Product `json:"products"`
	Process   []string  `json:"process"`
	Cases     []Case    `json:"cases"`
	FAQ       []QA      `json:"faq"`
}

// Default 返回一份可直接用的占位内容，商家改 site.json 即可覆盖。
func Default() Site {
	return Site{
		Name:      "猫栈工作室",
		Tagline:   "文章代抄 · 思政笔记 · GPT 直充",
		Intro:     "文章代抄千字 5 元，思政课笔记 20 元/份；GPT 套餐直充 135–750 元；免费提供桂电红/蓝纸，练习册 +3 元。正常最晚后天，当日加急 +15%。",
		Phone:     "",
		Wechat:    "your-wechat-id",
		Address:   "请在 site.json 填写门店地址",
		Hours:     "24小时营业",
		Mascot:    "/media/avatar-silver.jpg",
		ServiceQQ: "3964737922",
		Deco:      []string{"/media/deco-blue.jpg", "/media/deco-white.jpg", "/media/deco-brown.jpg"},
		Services: []Service{
			{Title: "文章代抄写", Desc: "千字 5 元，不足千字按千字；免费桂电红/蓝纸、A4；练习册 +3", Price: "¥5/千字"},
			{Title: "思政课笔记", Desc: "20 元/份；免费桂电红/蓝纸；练习册 +3", Price: "¥20/份"},
			{Title: "GPT 套餐直充", Desc: "ChatGPT Plus / Pro 套餐，135–750 元；下单后加客服 QQ 确认", Price: "¥135–750"},
		},
		Process: []string{"选商品与材质", "提交订单", "加客服 QQ 确认", "制作 / 直充 / 查进度"},
		Products: []Product{
			{Slug: "copy", Name: "文章代抄写", Desc: "千字 5 元，不足千字按千字；免费红/蓝纸、A4；练习册 +3", Price: "¥5/千字起", Emoji: "✍️", Tone: "sky", Tag: "常接", Image: "/media/product-copy.jpg", Materials: []string{"桂电红纸", "桂电蓝纸", "A4 纸", "练习册", "其他（备注里填写）"}},
			{Slug: "notes", Name: "思政课笔记", Desc: "20 元/份；免费桂电红/蓝纸；练习册 +3", Price: "¥20/份", Emoji: "📘", Tone: "lav", Tag: "热卖", Image: "/media/product-notes.jpg", Materials: []string{"桂电红纸", "桂电蓝纸", "A4 纸", "练习册", "其他（备注里填写）"}},
			{Slug: "gpt", Name: "GPT 套餐直充", Desc: "ChatGPT Plus / Pro 套餐直充，135–750 元；下单后加客服 QQ 确认套餐", Price: "¥135–750", Emoji: "🤖", Tone: "mint", Tag: "直充", Image: "/media/product-gpt.png", Contain: true, Materials: []string{"GPT Plus 套餐", "GPT Pro 套餐", "其他（备注里填写）"}},
		},
		FAQ: []QA{
			{Q: "代抄怎么计价？", A: "千字 5 元；不足千字按千字算；超过千字按四舍五入到千字计费。"},
			{Q: "纸张收费吗？", A: "代抄免费提供桂电红纸/蓝纸/A4；思政笔记免费提供红纸/蓝纸。"},
			{Q: "练习册怎么算？", A: "需要抄在练习册上加 3 元。"},
			{Q: "多久能好？", A: "正常最晚后天完成；当日加急需加收 15%。"},
			{Q: "GPT 套餐怎么充？", A: "Plus / Pro 套餐 135–750 元；下单选择套餐后加客服 QQ，确认套餐和账号信息后直充。"},
			{Q: "怎么付款？", A: "微信/支付宝/现金，报价确认后开始。"},
		},
	}
}

// Load 读取配置文件；文件不存在或格式错误时退回默认内容（页面不能因为少字段而挂）。
func Load(path string) Site {
	site := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return site
	}
	var parsed Site
	if err := json.Unmarshal(data, &parsed); err != nil {
		return site
	}
	merge(&site, parsed)
	return site
}

func merge(dst *Site, src Site) {
	if src.Name != "" {
		dst.Name = src.Name
	}
	if src.Tagline != "" {
		dst.Tagline = src.Tagline
	}
	if src.Intro != "" {
		dst.Intro = src.Intro
	}
	if src.Phone != "" {
		dst.Phone = src.Phone
	}
	if src.Wechat != "" {
		dst.Wechat = src.Wechat
	}
	if src.Address != "" {
		dst.Address = src.Address
	}
	if src.Hours != "" {
		dst.Hours = src.Hours
	}
	if src.Hero != "" {
		dst.Hero = src.Hero
	}
	if len(src.Services) > 0 {
		dst.Services = src.Services
	}
	if src.ServiceQQ != "" {
		dst.ServiceQQ = src.ServiceQQ
	}
	if len(src.Deco) > 0 {
		dst.Deco = src.Deco
	}
	if len(src.Products) > 0 {
		dst.Products = src.Products
	}
	if len(src.Process) > 0 {
		dst.Process = src.Process
	}
	if len(src.Cases) > 0 {
		dst.Cases = src.Cases
	}
	if len(src.FAQ) > 0 {
		dst.FAQ = src.FAQ
	}
}
