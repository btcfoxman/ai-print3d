package main

// Completed counts milestones, not elapsed time. A negative count indicates
// that the order has left the production flow.
type orderProgress struct {
	Completed int    `json:"completed"`
	Title     string `json:"title"`
	English   string `json:"english"`
	Hold      bool   `json:"hold"`
}

func orderStatus(stage, transfer string, hasPreview, needsAddress bool) orderProgress {
	switch {
	case stage == "modeling" && transfer == "running":
		return orderProgress{3, "3D 模型已生成，正在下载并校验", "3D model ready. Downloading and verifying the file", false}
	case stage == "modeling" && transfer == "queued":
		return orderProgress{3, "3D 模型已生成，等待重新下载", "3D model ready. Waiting to retry the download", false}
	case stage == "model_failed" && transfer == "failed":
		return orderProgress{3, "3D 模型已生成，文件接收异常，等待人工处理", "3D model ready. File transfer issue under review", true}
	}
	return productionProgress(stage, hasPreview, needsAddress)
}

func productionProgress(stage string, hasPreview, needsAddress bool) orderProgress {
	switch stage {
	case "pending":
		return orderProgress{0, "等待付款", "Awaiting payment", false}
	case "paid", "paused":
		if needsAddress {
			return orderProgress{1, "请补填收件地址", "Add your delivery address", true}
		}
		if stage == "paused" {
			completed := 1
			if hasPreview {
				completed = 2
			}
			return orderProgress{completed, "订单已暂停，请联系客服", "Order paused. Contact support", true}
		}
		return orderProgress{1, "请上传定制照片", "Upload your photos", false}
	case "drawing":
		return orderProgress{2, "正在生成造型", "Creating your design", false}
	case "preview":
		return orderProgress{2, "请选择并确认造型", "Choose and approve a design", false}
	case "modeling":
		return orderProgress{3, "正在生成 3D 模型", "Creating your 3D model", false}
	case "model_failed":
		return orderProgress{3, "建模异常，等待人工处理", "Modeling issue under review", true}
	case "review":
		return orderProgress{3, "正在审核模型", "Reviewing your 3D model", false}
	case "refine_review":
		return orderProgress{4, "精修模型审核中", "Reviewing the refined model", false}
	case "slice_review":
		return orderProgress{4, "打印切片审核中", "Reviewing the print file", false}
	case "refining":
		return orderProgress{4, "正在精修模型", "Refining the 3D model", false}
	case "slicing":
		return orderProgress{4, "正在准备打印切片", "Slicing your model for printing", false}
	case "queued":
		return orderProgress{4, "已排队，等待打印", "In the print queue", false}
	case "printing":
		return orderProgress{4, "正在打印摆件", "Printing your figurine", false}
	case "clear_bed":
		return orderProgress{5, "打印完成，等待取件质检", "Printed and awaiting inspection", false}
	case "quality":
		return orderProgress{5, "正在检查成品", "Inspecting your figurine", false}
	case "packing":
		return orderProgress{6, "质检通过，正在打包", "Passed inspection and being packed", false}
	case "shipped":
		return orderProgress{7, "已发货，等待收货", "Shipped · Awaiting receipt", false}
	case "received":
		return orderProgress{8, "已收货，待确认完成", "Received · Check your order", false}
	case "completed":
		return orderProgress{9, "订单已完成", "Order complete", false}
	case "expired":
		return orderProgress{-1, "未付款，订单已关闭", "Unpaid order closed", true}
	case "refund_review":
		return orderProgress{-1, "已停止制作，正在审核退款", "Production stopped. Refund under review", true}
	case "refunded":
		return orderProgress{-1, "已退款", "Refunded", false}
	default:
		return orderProgress{-1, "正在更新订单状态", "Updating order status", true}
	}
}
