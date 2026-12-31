package openapi

// BuildOpenAPISpec 返回标准 OpenAPI 3.0.3 JSON 规范对象，外部研发可直接导入 Swagger/Postman 或生成多语言 SDK。
func BuildOpenAPISpec() map[string]any {
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       "InfoHub Enterprise Knowledge Data Middle-Platform Open API",
			"version":     "1.0.0",
			"description": "InfoHub 面向外部软件（ERP / OA / CRM / BI / 自研 AI Agent）的标准化企业知识数据中台开放接口。内置 API Key 能力隔离、受控员工身份透传（X-Acting-User-ID）、部门/白名单权限守卫与敏感数据本地混合路由。",
		},
		"servers": []map[string]any{
			{"url": "/api/open/v1", "description": "Current deployment"},
		},
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"ApiKeyAuth": map[string]any{
					"type": "apiKey",
					"in":   "header",
					"name": "X-API-Key",
				},
			},
			"parameters": map[string]any{
				"ActingUserHeader": map[string]any{
					"name":        "X-Acting-User-ID",
					"in":          "header",
					"required":    false,
					"description": "受控员工身份透传（需 Key 具备 impersonate 或 full_access 能力）：支持本地 UserID、邮箱或企微 userid，穿透部门/白名单/离职停权守卫。",
					"schema":      map[string]any{"type": "string"},
				},
			},
		},
		"security": []map[string]any{{"ApiKeyAuth": []string{}}},
		"paths": map[string]any{
			"/spec": map[string]any{
				"get": map[string]any{
					"summary":  "获取 OpenAPI 3.0.3 规范文档（公开）",
					"security": []any{},
					"responses": map[string]any{
						"200": map[string]any{"description": "OpenAPI JSON"},
					},
				},
			},
			"/knowledge-bases": map[string]any{
				"get": map[string]any{
					"summary":     "列出当前 API Key 有权访问的知识库目录",
					"description": "需要 retrieve 或 full_access 能力。",
					"responses": map[string]any{
						"200": map[string]any{"description": "知识库列表"},
					},
				},
			},
			"/documents": map[string]any{
				"post": map[string]any{
					"summary":     "写入或幂等更新知识文档（支持 JSON 与 multipart/form-data）",
					"description": "需要 ingest 或 full_access 能力。提供 external_id 时按 (tenant_id, kb_id, external_id) 自动幂等替换旧文档，支持设置 sensitivity_level 与 owner_dept_id。",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type":     "object",
									"required": []string{"kb_id", "title", "content"},
									"properties": map[string]any{
										"kb_id":             map[string]any{"type": "string"},
										"external_id":       map[string]any{"type": "string", "description": "外部系统主键（幂等键）"},
										"source_system":     map[string]any{"type": "string", "description": "来源系统标识（如 erp / oa / plm）"},
										"source_url":        map[string]any{"type": "string", "description": "来源业务系统单据跳转链接"},
										"title":             map[string]any{"type": "string"},
										"content":           map[string]any{"type": "string"},
										"format":            map[string]any{"type": "string", "enum": []string{"markdown", "txt"}, "default": "markdown"},
										"sensitivity_level": map[string]any{"type": "string", "enum": []string{"PUBLIC", "INTERNAL", "SENSITIVE", "RESTRICTED"}},
										"owner_dept_id":     map[string]any{"type": "integer"},
										"metadata":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
									},
								},
							},
							"multipart/form-data": map[string]any{
								"schema": map[string]any{
									"type":     "object",
									"required": []string{"kb_id", "file"},
									"properties": map[string]any{
										"kb_id":             map[string]any{"type": "string"},
										"external_id":       map[string]any{"type": "string"},
										"source_system":     map[string]any{"type": "string"},
										"sensitivity_level": map[string]any{"type": "string"},
										"owner_dept_id":     map[string]any{"type": "integer"},
										"file":              map[string]any{"type": "string", "format": "binary"},
									},
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "写入成功（幂等替换或新建）"},
						"201": map[string]any{"description": "新建成功"},
					},
				},
			},
			"/documents/batch": map[string]any{
				"post": map[string]any{
					"summary":     "批量写入或幂等更新知识文档（单次最多 100 条）",
					"description": "需要 ingest 或 full_access 能力。单条失败不会中断整个批次，返回逐条结果与汇总统计。",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type":     "object",
									"required": []string{"items"},
									"properties": map[string]any{
										"kb_id":         map[string]any{"type": "string", "description": "默认目标知识库 ID（可被单条覆盖）"},
										"source_system": map[string]any{"type": "string", "description": "默认来源系统标识（可被单条覆盖）"},
										"items": map[string]any{
											"type":     "array",
											"maxItems": 100,
											"items": map[string]any{
												"type":     "object",
												"required": []string{"title", "content"},
												"properties": map[string]any{
													"kb_id":             map[string]any{"type": "string"},
													"external_id":       map[string]any{"type": "string"},
													"source_system":     map[string]any{"type": "string"},
													"source_url":        map[string]any{"type": "string"},
													"title":             map[string]any{"type": "string"},
													"content":           map[string]any{"type": "string"},
													"format":            map[string]any{"type": "string", "enum": []string{"markdown", "txt"}},
													"sensitivity_level": map[string]any{"type": "string", "enum": []string{"PUBLIC", "INTERNAL", "SENSITIVE", "RESTRICTED"}},
													"owner_dept_id":     map[string]any{"type": "integer"},
													"metadata":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
												},
											},
										},
									},
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "批次处理完成（含 total/created/updated/unchanged/failed 与逐条结果）"},
						"400": map[string]any{"description": "请求非法或超过 100 条上限"},
					},
				},
			},
			"/documents/by-external/{external_id}/status": map[string]any{
				"get": map[string]any{
					"summary":     "按外部业务主键回查文档解析与入湖状态",
					"description": "具备 retrieve、ingest 或 full_access 任一能力即可调用。",
					"parameters": []map[string]any{
						{"name": "external_id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}},
						{"name": "kb_id", "in": "query", "required": false, "schema": map[string]any{"type": "string"}},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "返回实时 parse_status、enable_status、error_message 与最近入湖流水"},
						"404": map[string]any{"description": "未找到映射"},
					},
				},
			},
			"/documents/by-external/{external_id}": map[string]any{
				"delete": map[string]any{
					"summary":     "按外部业务主键级联删除文档",
					"description": "需要 ingest 或 full_access 能力。可选 query 参数 kb_id 限定知识库。",
					"parameters": []map[string]any{
						{"name": "external_id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}},
						{"name": "kb_id", "in": "query", "required": false, "schema": map[string]any{"type": "string"}},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "删除成功"},
						"404": map[string]any{"description": "未找到映射"},
					},
				},
			},
			"/retrieve": map[string]any{
				"post": map[string]any{
					"summary":     "纯知识检索召回（返回带权限过滤与溯源元信息的 Top-K 片段）",
					"description": "需要 retrieve 或 full_access 能力。自动执行部门/白名单权限守卫、文档生命周期过滤与敏感数据本地路由。",
					"parameters":  []map[string]any{{"$ref": "#/components/parameters/ActingUserHeader"}},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type":     "object",
									"required": []string{"query"},
									"properties": map[string]any{
										"query":              map[string]any{"type": "string"},
										"knowledge_base_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
										"knowledge_ids":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
										"top_k":              map[string]any{"type": "integer", "default": 5, "maximum": 50},
										"vector_threshold":   map[string]any{"type": "number"},
										"keyword_threshold":  map[string]any{"type": "number"},
									},
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "结构化召回片段列表"},
					},
				},
			},
			"/ask": map[string]any{
				"post": map[string]any{
					"summary":     "托管知识问答（支持同步 JSON 与 SSE 流式，内置权限边界、混合路由与幻觉兜底）",
					"description": "需要 chat 或 full_access 能力。",
					"parameters":  []map[string]any{{"$ref": "#/components/parameters/ActingUserHeader"}},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type":     "object",
									"required": []string{"query"},
									"properties": map[string]any{
										"query":              map[string]any{"type": "string"},
										"knowledge_base_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
										"knowledge_ids":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
										"session_id":         map[string]any{"type": "string", "description": "可选：复用多轮会话 ID"},
										"stream":             map[string]any{"type": "boolean", "default": false},
									},
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "带引用溯源的答案 JSON 或 text/event-stream 流"},
					},
				},
			},
			"/semantic/context": map[string]any{
				"post": map[string]any{
					"summary":     "获取业务语义、指标口径、Query 改写与回答模板约束上下文",
					"description": "需要 retrieve 或 full_access 能力。供经营驾驶舱与 SCM 排产 Agent 在生成 SQL / 推演前获取确定性业务口径。",
					"parameters":  []map[string]any{{"$ref": "#/components/parameters/ActingUserHeader"}},
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type":     "object",
									"required": []string{"query"},
									"properties": map[string]any{
										"query":  map[string]any{"type": "string"},
										"domain": map[string]any{"type": "string", "enum": []string{"cockpit", "finite_capacity", "order_driven", "general"}},
										"limit":  map[string]any{"type": "integer", "default": 5},
									},
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "结构化语义上下文与 constraint_prompt"},
					},
				},
			},
			"/experiences": map[string]any{
				"post": map[string]any{
					"summary":     "人工确认后幂等回写排产/经营决策经验（支持成功经验与踩坑反例）",
					"description": "需要 ingest 或 full_access 能力。scheduling_mode 区分有限排产（finite_capacity）与按订单需求排产（order_driven）。",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type":     "object",
									"required": []string{"title"},
									"properties": map[string]any{
										"external_id":          map[string]any{"type": "string"},
										"source_system":        map[string]any{"type": "string"},
										"scheduling_mode":      map[string]any{"type": "string", "enum": []string{"finite_capacity", "order_driven", "cockpit", "general"}},
										"scenario_type":        map[string]any{"type": "string"},
										"outcome":              map[string]any{"type": "string", "enum": []string{"success", "pitfall"}},
										"title":                map[string]any{"type": "string"},
										"context_summary":      map[string]any{"type": "string"},
										"action_taken":         map[string]any{"type": "string"},
										"lesson_learned":       map[string]any{"type": "string"},
										"constraints_snapshot": map[string]any{"type": "object"},
										"impact_metrics":       map[string]any{"type": "object"},
										"confirmed_by":         map[string]any{"type": "string"},
										"classification":       map[string]any{"type": "string", "enum": []string{"PUBLIC", "INTERNAL", "SENSITIVE", "RESTRICTED"}},
									},
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "写入成功"},
					},
				},
			},
			"/experiences/recall": map[string]any{
				"post": map[string]any{
					"summary":     "按排产模式双轨召回历史成功方案与踩坑反例",
					"description": "需要 retrieve 或 full_access 能力。默认返回 Top-3 成功经验 + Top-2 踩坑反例，严格隔离 finite_capacity 与 order_driven。",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"query":           map[string]any{"type": "string"},
										"scheduling_mode": map[string]any{"type": "string", "enum": []string{"finite_capacity", "order_driven", "cockpit", "general"}},
										"scenario_type":   map[string]any{"type": "string"},
										"success_limit":   map[string]any{"type": "integer", "default": 3},
										"pitfall_limit":   map[string]any{"type": "integer", "default": 2},
									},
								},
							},
						},
					},
					"responses": map[string]any{
						"200": map[string]any{"description": "双轨正反经验列表与 prompt_summary"},
					},
				},
			},
		},
	}
}
