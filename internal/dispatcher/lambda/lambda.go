package lambda

import (
	"context"
	"encoding/json"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/google/uuid"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type LambdaDispatcher struct {
	client       *lambda.Client
	functionName string
}

func NewLambdaDispatcher(ctx context.Context, region string, env string, functionName string) (*LambdaDispatcher, error) {
	sdkCfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, err
	}
	client := lambda.NewFromConfig(sdkCfg, func(o *lambda.Options) {
		if env == "dev" || env == "development" {
			o.BaseEndpoint = aws.String("http://localhost:4566")
		}
	})
	return &LambdaDispatcher{
		client:       client,
		functionName: functionName,
	}, nil
}

func (ld *LambdaDispatcher) Dispatch(ctx context.Context, jobId string, stage types.JobStage) error {
	dispatchId := uuid.NewString()

	payload, _ := json.Marshal(map[string]string{
		"dispatch_id": dispatchId,
		"job_id":      jobId,
		"job_stage":   string(stage),
	})
	_, err := ld.client.Invoke(ctx, &lambda.InvokeInput{
		FunctionName:   aws.String(ld.functionName),
		InvocationType: lambdatypes.InvocationTypeEvent,
		Payload:        payload,
	})
	return err
}
