package awsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const dynamoServiceName = "dynamodb"

var ErrConditionalCheckFailed = errors.New("dynamodb conditional check failed")

type DynamoConfig struct {
	Region             string
	TableName          string
	Endpoint           string
	Credentials        Credentials
	CredentialProvider CredentialProvider
}

type AttrValue struct {
	S    *string `json:"S,omitempty"`
	N    *string `json:"N,omitempty"`
	BOOL *bool   `json:"BOOL,omitempty"`
}

func S(v string) AttrValue {
	return AttrValue{S: &v}
}

func N(v int64) AttrValue {
	s := strconv.FormatInt(v, 10)
	return AttrValue{N: &s}
}

func BoolAttr(v bool) AttrValue {
	return AttrValue{BOOL: &v}
}

func GetS(item map[string]AttrValue, key string) string {
	if v, ok := item[key]; ok && v.S != nil {
		return *v.S
	}
	return ""
}

func GetN(item map[string]AttrValue, key string) int64 {
	if v, ok := item[key]; ok && v.N != nil {
		n, _ := strconv.ParseInt(*v.N, 10, 64)
		return n
	}
	return 0
}

type DynamoDBClient struct {
	cfg        DynamoConfig
	httpClient *http.Client
	nowFunc    func() time.Time
}

func NewDynamoDBClient(cfg DynamoConfig, httpClient *http.Client) *DynamoDBClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.CredentialProvider == nil {
		cfg.CredentialProvider = NewStaticCredentialsProvider(cfg.Credentials)
	}
	return &DynamoDBClient{
		cfg:        cfg,
		httpClient: httpClient,
		nowFunc:    time.Now,
	}
}

func (c *DynamoDBClient) endpointURL() string {
	if c.cfg.Endpoint != "" {
		return strings.TrimRight(c.cfg.Endpoint, "/") + "/"
	}
	return fmt.Sprintf("https://dynamodb.%s.amazonaws.com/", c.cfg.Region)
}

func (c *DynamoDBClient) call(ctx context.Context, action string, reqBody any, respBody any) error {
	creds, err := c.cfg.CredentialProvider.Resolve(ctx)
	if err != nil {
		return errors.New("AWS credentials are required for DynamoDB operations")
	}
	if c.cfg.TableName == "" {
		return errors.New("DynamoDB table name is not configured")
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("marshaling DynamoDB %s: %w", action, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpointURL(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", "DynamoDB_20120810."+action)

	SignRequest(req, payload, c.cfg.Region, dynamoServiceName, creds, c.nowFunc(), false)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("calling DynamoDB %s: %w", action, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading DynamoDB %s response: %w", action, err)
	}

	if resp.StatusCode != http.StatusOK {
		var errResp struct {
			Type    string `json:"__type"`
			Message string `json:"message"`
			MsgAlt  string `json:"Message"`
		}
		_ = json.Unmarshal(body, &errResp)
		if strings.Contains(errResp.Type, "ConditionalCheckFailedException") {
			return ErrConditionalCheckFailed
		}
		msg := errResp.Message
		if msg == "" {
			msg = errResp.MsgAlt
		}
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return fmt.Errorf("DynamoDB %s error (%s): %s", action, errResp.Type, msg)
	}

	if respBody != nil && len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, respBody); err != nil {
			return fmt.Errorf("decoding DynamoDB %s response: %w", action, err)
		}
	}
	return nil
}

func (c *DynamoDBClient) PutItem(ctx context.Context, item map[string]AttrValue, conditionExpr string) error {
	payload := map[string]any{
		"TableName": c.cfg.TableName,
		"Item":      item,
	}
	if conditionExpr != "" {
		payload["ConditionExpression"] = conditionExpr
	}
	return c.call(ctx, "PutItem", payload, nil)
}

func (c *DynamoDBClient) GetItem(ctx context.Context, key map[string]AttrValue) (map[string]AttrValue, bool, error) {
	payload := map[string]any{
		"TableName":      c.cfg.TableName,
		"Key":            key,
		"ConsistentRead": true,
	}
	var resp struct {
		Item map[string]AttrValue `json:"Item"`
	}
	if err := c.call(ctx, "GetItem", payload, &resp); err != nil {
		return nil, false, err
	}
	if len(resp.Item) == 0 {
		return nil, false, nil
	}
	return resp.Item, true, nil
}

type UpdateItemInput struct {
	Key                       map[string]AttrValue
	UpdateExpression          string
	ConditionExpression       string
	ExpressionAttributeNames  map[string]string
	ExpressionAttributeValues map[string]AttrValue
}

func (c *DynamoDBClient) UpdateItem(ctx context.Context, in UpdateItemInput) error {
	payload := map[string]any{
		"TableName":        c.cfg.TableName,
		"Key":              in.Key,
		"UpdateExpression": in.UpdateExpression,
	}
	if in.ConditionExpression != "" {
		payload["ConditionExpression"] = in.ConditionExpression
	}
	if len(in.ExpressionAttributeNames) > 0 {
		payload["ExpressionAttributeNames"] = in.ExpressionAttributeNames
	}
	if len(in.ExpressionAttributeValues) > 0 {
		payload["ExpressionAttributeValues"] = in.ExpressionAttributeValues
	}
	return c.call(ctx, "UpdateItem", payload, nil)
}

func (c *DynamoDBClient) DeleteItem(ctx context.Context, key map[string]AttrValue) error {
	payload := map[string]any{
		"TableName": c.cfg.TableName,
		"Key":       key,
	}
	return c.call(ctx, "DeleteItem", payload, nil)
}

type DeleteItemInput struct {
	Key                       map[string]AttrValue
	ConditionExpression       string
	ExpressionAttributeNames  map[string]string
	ExpressionAttributeValues map[string]AttrValue
	ReturnValues              string
}

// DeleteItemConditional executes a conditional DeleteItem and optionally returns
// the deleted attributes (when ReturnValues is set to "ALL_OLD").
func (c *DynamoDBClient) DeleteItemConditional(ctx context.Context, in DeleteItemInput) (map[string]AttrValue, error) {
	payload := map[string]any{
		"TableName": c.cfg.TableName,
		"Key":       in.Key,
	}
	if in.ConditionExpression != "" {
		payload["ConditionExpression"] = in.ConditionExpression
	}
	if len(in.ExpressionAttributeNames) > 0 {
		payload["ExpressionAttributeNames"] = in.ExpressionAttributeNames
	}
	if len(in.ExpressionAttributeValues) > 0 {
		payload["ExpressionAttributeValues"] = in.ExpressionAttributeValues
	}
	if in.ReturnValues != "" {
		payload["ReturnValues"] = in.ReturnValues
	}

	var resp struct {
		Attributes map[string]AttrValue `json:"Attributes"`
	}
	if err := c.call(ctx, "DeleteItem", payload, &resp); err != nil {
		return nil, err
	}
	return resp.Attributes, nil
}

type QueryInput struct {
	IndexName                 string
	KeyConditionExpression    string
	FilterExpression          string
	ExpressionAttributeNames  map[string]string
	ExpressionAttributeValues map[string]AttrValue
	ScanIndexForward          *bool
	Limit                     int
}

func (c *DynamoDBClient) Query(ctx context.Context, in QueryInput) ([]map[string]AttrValue, error) {
	var results []map[string]AttrValue
	var startKey map[string]AttrValue

	for {
		payload := map[string]any{
			"TableName":              c.cfg.TableName,
			"KeyConditionExpression": in.KeyConditionExpression,
		}
		if in.IndexName != "" {
			payload["IndexName"] = in.IndexName
		}
		if in.FilterExpression != "" {
			payload["FilterExpression"] = in.FilterExpression
		}
		if len(in.ExpressionAttributeNames) > 0 {
			payload["ExpressionAttributeNames"] = in.ExpressionAttributeNames
		}
		if len(in.ExpressionAttributeValues) > 0 {
			payload["ExpressionAttributeValues"] = in.ExpressionAttributeValues
		}
		if in.ScanIndexForward != nil {
			payload["ScanIndexForward"] = *in.ScanIndexForward
		}
		if in.Limit > 0 {
			remaining := in.Limit - len(results)
			if remaining <= 0 {
				break
			}
			payload["Limit"] = remaining
		}
		if len(startKey) > 0 {
			payload["ExclusiveStartKey"] = startKey
		}

		var resp struct {
			Items            []map[string]AttrValue `json:"Items"`
			LastEvaluatedKey map[string]AttrValue   `json:"LastEvaluatedKey"`
		}
		if err := c.call(ctx, "Query", payload, &resp); err != nil {
			return nil, err
		}

		results = append(results, resp.Items...)
		if len(resp.LastEvaluatedKey) == 0 || (in.Limit > 0 && len(results) >= in.Limit) {
			break
		}
		startKey = resp.LastEvaluatedKey
	}

	return results, nil
}
