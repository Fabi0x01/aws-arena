package cfn

import (
	"encoding/json"
	"fmt"
)

// expandSAM expands core AWS::Serverless-2016-10-31 resources into standard CloudFormation resources.
func expandSAM(tpl *Template) {
	added := map[string]TemplateResource{}
	toDelete := []string{}

	for logicalID, res := range tpl.Resources {
		switch res.Type {
		case "AWS::Serverless::SimpleTable":
			pkName := "id"
			pkType := "S"
			if pk, ok := res.Properties["PrimaryKey"].(map[string]any); ok {
				if n, ok := pk["Name"].(string); ok && n != "" {
					pkName = n
				}
				if t, ok := pk["Type"].(string); ok && t != "" {
					pkType = t
				}
			}
			props := map[string]any{
				"BillingMode": "PAY_PER_REQUEST",
				"AttributeDefinitions": []any{
					map[string]any{"AttributeName": pkName, "AttributeType": pkType},
				},
				"KeySchema": []any{
					map[string]any{"AttributeName": pkName, "KeyType": "HASH"},
				},
			}
			if tn, ok := res.Properties["TableName"]; ok {
				props["TableName"] = tn
			}
			added[logicalID] = TemplateResource{
				Type:       "AWS::DynamoDB::Table",
				Properties: props,
				DependsOn:  res.DependsOn,
				Condition:  res.Condition,
			}

		case "AWS::Serverless::Api":
			stageName := "Prod"
			if sn, ok := res.Properties["StageName"].(string); ok && sn != "" {
				stageName = sn
			}
			apiName := logicalID
			if n, ok := res.Properties["Name"].(string); ok && n != "" {
				apiName = n
			}
			added[logicalID] = TemplateResource{
				Type:       "AWS::ApiGateway::RestApi",
				Properties: map[string]any{"Name": apiName},
				Condition:  res.Condition,
			}
			depID := logicalID + "Deployment"
			added[depID] = TemplateResource{
				Type:       "AWS::ApiGateway::Deployment",
				Properties: map[string]any{"RestApiId": map[string]any{"Ref": logicalID}},
				DependsOn:  logicalID,
			}
			added[logicalID+"Stage"] = TemplateResource{
				Type: "AWS::ApiGateway::Stage",
				Properties: map[string]any{
					"RestApiId":    map[string]any{"Ref": logicalID},
					"DeploymentId": map[string]any{"Ref": depID},
					"StageName":    stageName,
				},
			}

		case "AWS::Serverless::HttpApi":
			stageName := "$default"
			if sn, ok := res.Properties["StageName"].(string); ok && sn != "" {
				stageName = sn
			}
			added[logicalID] = TemplateResource{
				Type: "AWS::ApiGatewayV2::Api",
				Properties: map[string]any{
					"Name":         logicalID,
					"ProtocolType": "HTTP",
				},
				Condition: res.Condition,
			}
			added[logicalID+"Stage"] = TemplateResource{
				Type: "AWS::ApiGatewayV2::Stage",
				Properties: map[string]any{
					"ApiId":      map[string]any{"Ref": logicalID},
					"StageName":  stageName,
					"AutoDeploy": true,
				},
			}

		case "AWS::Serverless::Function":
			roleProp := res.Properties["Role"]
			if roleProp == nil {
				roleID := logicalID + "Role"
				added[roleID] = TemplateResource{
					Type: "AWS::IAM::Role",
					Properties: map[string]any{
						"AssumeRolePolicyDocument": map[string]any{
							"Version": "2012-10-17",
							"Statement": []any{
								map[string]any{
									"Effect":    "Allow",
									"Principal": map[string]any{"Service": "lambda.amazonaws.com"},
									"Action":    "sts:AssumeRole",
								},
							},
						},
					},
				}
				roleProp = map[string]any{"Fn::GetAtt": []any{roleID, "Arn"}}
			}
			fnProps := map[string]any{
				"Role": roleProp,
			}
			for _, k := range []string{"FunctionName", "Runtime", "Handler", "Timeout", "MemorySize", "Environment", "Description", "Layers", "VpcConfig"} {
				if v, ok := res.Properties[k]; ok {
					fnProps[k] = v
				}
			}
			if _, hasCode := res.Properties["Code"]; hasCode {
				fnProps["Code"] = res.Properties["Code"]
			} else if inline, ok := res.Properties["InlineCode"]; ok {
				fnProps["Code"] = map[string]any{"ZipFile": inline}
			}
			added[logicalID] = TemplateResource{
				Type:       "AWS::Lambda::Function",
				Properties: fnProps,
				DependsOn:  res.DependsOn,
				Condition:  res.Condition,
			}

			// Expand Events
			if events, ok := res.Properties["Events"].(map[string]any); ok {
				for evName, evRaw := range events {
					ev, ok := evRaw.(map[string]any)
					if !ok {
						continue
					}
					evType, _ := ev["Type"].(string)
					evProps, _ := ev["Properties"].(map[string]any)
					switch evType {
					case "SQS", "Kinesis", "DynamoDB":
						if src, ok := evProps["Queue"]; ok {
							added[logicalID+evName+"ESM"] = TemplateResource{
								Type: "AWS::Lambda::EventSourceMapping",
								Properties: map[string]any{
									"FunctionName":   map[string]any{"Ref": logicalID},
									"EventSourceArn": src,
								},
							}
						} else if src, ok := evProps["Stream"]; ok {
							added[logicalID+evName+"ESM"] = TemplateResource{
								Type: "AWS::Lambda::EventSourceMapping",
								Properties: map[string]any{
									"FunctionName":   map[string]any{"Ref": logicalID},
									"EventSourceArn": src,
								},
							}
						}
					case "Schedule":
						if expr, ok := evProps["Schedule"]; ok {
							ruleID := logicalID + evName + "Rule"
							added[ruleID] = TemplateResource{
								Type: "AWS::Events::Rule",
								Properties: map[string]any{
									"ScheduleExpression": expr,
									"Targets": []any{
										map[string]any{
											"Id":  "1",
											"Arn": map[string]any{"Fn::GetAtt": []any{logicalID, "Arn"}},
										},
									},
								},
							}
							added[logicalID+evName+"Perm"] = TemplateResource{
								Type: "AWS::Lambda::Permission",
								Properties: map[string]any{
									"FunctionName": map[string]any{"Ref": logicalID},
									"Action":       "lambda:InvokeFunction",
									"Principal":    "events.amazonaws.com",
									"SourceArn":    map[string]any{"Fn::GetAtt": []any{ruleID, "Arn"}},
								},
							}
						}
					}
				}
			}

		case "AWS::Serverless::StateMachine":
			roleProp := res.Properties["Role"]
			if roleProp == nil {
				roleID := logicalID + "Role"
				added[roleID] = TemplateResource{
					Type: "AWS::IAM::Role",
					Properties: map[string]any{
						"AssumeRolePolicyDocument": map[string]any{
							"Version": "2012-10-17",
							"Statement": []any{
								map[string]any{
									"Effect":    "Allow",
									"Principal": map[string]any{"Service": "states.amazonaws.com"},
									"Action":    "sts:AssumeRole",
								},
							},
						},
					},
				}
				roleProp = map[string]any{"Fn::GetAtt": []any{roleID, "Arn"}}
			}
			smProps := map[string]any{
				"RoleArn": roleProp,
			}
			for _, k := range []string{"Name", "Definition", "DefinitionString", "Type"} {
				if v, ok := res.Properties[k]; ok {
					smProps[k] = v
				}
			}
			if d, ok := smProps["Definition"]; ok && smProps["DefinitionString"] == nil {
				if ds, isStr := d.(string); isStr {
					smProps["DefinitionString"] = ds
				} else if raw, err := json.Marshal(d); err == nil {
					smProps["DefinitionString"] = string(raw)
				} else {
					smProps["DefinitionString"] = fmt.Sprint(d)
				}
			}
			added[logicalID] = TemplateResource{
				Type:       "AWS::StepFunctions::StateMachine",
				Properties: smProps,
				DependsOn:  res.DependsOn,
				Condition:  res.Condition,
			}

		default:
			_ = toDelete
		}
	}

	for _, k := range toDelete {
		delete(tpl.Resources, k)
	}
	for k, v := range added {
		tpl.Resources[k] = v
	}
}
