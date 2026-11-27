// Command workorder-import 批量建单：从标准输入/文件按行读取「品名|规格」。
//
// 用法：
//
//	printf '形势与政策|A4\n毛概|桂电练习本\n' | go run ./cmd/workorder-import --customer 未填写
//	go run ./cmd/workorder-import --cancel 0001-20261126-7K3Q
package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"workorder/internal/config"
	"workorder/internal/store"
)

func main() {
	customer := flag.String("customer", "未填写", "客户名（留空的数据用这个占位）")
	phone := flag.String("phone", "", "手机号（可空，仅网站单必填）")
	qty := flag.Float64("qty", 1, "每单数量")
	file := flag.String("file", "", "输入文件，默认标准输入")
	source := flag.String("source", "staff", "来源标记")
	cancel := flag.String("cancel", "", "作废指定单号，逗号分隔")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}
	tz, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		log.Fatalf("时区错误: %v", err)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "workorder.db"), tz)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	if *cancel != "" {
		for _, id := range strings.Split(*cancel, ",") {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if err := st.SetStatus(id, "cancelled", "import", "验证单/批量作废"); err != nil {
				log.Fatalf("作废 %s 失败: %v", id, err)
			}
			fmt.Printf("作废 %s\n", id)
		}
		return
	}

	var scanner *bufio.Scanner
	if *file != "" {
		f, err := os.Open(*file)
		if err != nil {
			log.Fatalf("打开文件失败: %v", err)
		}
		defer f.Close()
		scanner = bufio.NewScanner(f)
	} else {
		scanner = bufio.NewScanner(os.Stdin)
	}

	count := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, spec, _ := strings.Cut(line, "|")
		name = strings.TrimSpace(name)
		spec = strings.TrimSpace(spec)
		if name == "" {
			continue
		}
		order, err := st.CreateOrder(store.CreateOrderInput{
			CustomerName:  *customer,
			Phone:         *phone,
			Source:        *source,
			CreatedBy:     "import",
			CreatedByName: "批量导入",
			Items:         []store.Item{{Name: name, Spec: spec, Qty: *qty}},
		})
		if err != nil {
			log.Fatalf("第 %d 条失败: %v", count+1, err)
		}
		fmt.Printf("%s\t%s\t%s\n", order.ID, name, spec)
		count++
	}
	if err := scanner.Err(); err != nil {
		log.Fatalf("读取输入失败: %v", err)
	}
	fmt.Printf("导入完成：%d 单\n", count)
}
