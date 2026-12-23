package billing

// LineItem represents a single priced AWS resource in the active session.
type LineItem struct {
	Service      string            `json:"service"`
	AccountID    string            `json:"account_id"`
	Region       string            `json:"region"`
	ResourceID   string            `json:"resource_id"`
	InstanceType string            `json:"instance_type,omitempty"`
	UsageType    string            `json:"usage_type,omitempty"`
	CurrentUSD   float64           `json:"current_usd"`
	MonthlyUSD   float64           `json:"monthly_usd"`
	UsageQty     float64           `json:"usage_qty"`
	UsageUnit    string            `json:"usage_unit"`
	Tags         map[string]string `json:"tags,omitempty"`
}

// ServiceCost summarizes estimated cost for one AWS service.
type ServiceCost struct {
	Service string  `json:"service"`
	USD     float64 `json:"usd"`
}

// CostSummary mirrors the summary shape consumed by Console Home widgets and Cost Explorer.
type CostSummary struct {
	CurrentMonthUSD float64       `json:"current_month_usd"`
	ForecastedUSD   float64       `json:"forecasted_usd"`
	ByService       []ServiceCost `json:"by_service"`
}

type BudgetAmount struct {
	Amount string `json:"Amount"`
	Unit   string `json:"Unit"`
}

type Budget struct {
	BudgetName      string            `json:"BudgetName"`
	BudgetType      string            `json:"BudgetType"`
	TimeUnit        string            `json:"TimeUnit"`
	BudgetLimit     *BudgetAmount     `json:"BudgetLimit,omitempty"`
	CostFilters     map[string][]any  `json:"CostFilters,omitempty"`
	CostTypes       map[string]bool   `json:"CostTypes,omitempty"`
	TimePeriod      map[string]string `json:"TimePeriod,omitempty"`
	CalculatedSpend *CalculatedSpend  `json:"CalculatedSpend,omitempty"`
	LastUpdatedTime float64           `json:"LastUpdatedTime,omitempty"`
}

type CalculatedSpend struct {
	ActualSpend     BudgetAmount `json:"ActualSpend"`
	ForecastedSpend BudgetAmount `json:"ForecastedSpend"`
}

type Notification struct {
	NotificationType   string  `json:"NotificationType"`
	ComparisonOperator string  `json:"ComparisonOperator"`
	Threshold          float64 `json:"Threshold"`
	ThresholdType      string  `json:"ThresholdType,omitempty"`
	NotificationState  string  `json:"NotificationState,omitempty"`
}

type Subscriber struct {
	SubscriptionType string `json:"SubscriptionType"`
	Address          string `json:"Address"`
}

type NotificationEntry struct {
	Notification Notification `json:"Notification"`
	Subscribers  []Subscriber `json:"Subscribers,omitempty"`
}

type CostFilter struct {
	Dimensions *struct {
		Key    string   `json:"Key"`
		Values []string `json:"Values"`
	} `json:"Dimensions,omitempty"`
	Tags *struct {
		Key    string   `json:"Key"`
		Values []string `json:"Values"`
	} `json:"Tags,omitempty"`
	And []*CostFilter `json:"And,omitempty"`
	Or  []*CostFilter `json:"Or,omitempty"`
	Not *CostFilter   `json:"Not,omitempty"`
}

type AnomalyMonitor struct {
	MonitorArn       string  `json:"MonitorArn"`
	MonitorName      string  `json:"MonitorName"`
	MonitorType      string  `json:"MonitorType"`
	MonitorDimension string  `json:"MonitorDimension,omitempty"`
	ThresholdUSD     float64 `json:"ThresholdUSD,omitempty"`
	CreationDate     string  `json:"CreationDate"`
}

type AnomalySubscription struct {
	SubscriptionArn  string   `json:"SubscriptionArn"`
	SubscriptionName string   `json:"SubscriptionName"`
	MonitorArnList   []string `json:"MonitorArnList"`
	Threshold        float64  `json:"Threshold"`
	Frequency        string   `json:"Frequency"`
	Subscribers      []any    `json:"Subscribers,omitempty"`
}
