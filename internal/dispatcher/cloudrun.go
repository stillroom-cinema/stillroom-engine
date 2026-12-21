package dispatcher

import (
	"context"
	"fmt"
	"strings"
	"time"

	run "cloud.google.com/go/run/apiv2"
	"cloud.google.com/go/run/apiv2/runpb"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"google.golang.org/api/option"
)

func NewCloudRunJobsClient(ctx context.Context, local bool, endpoint string) (*run.JobsClient, error) {
	if local {
		return run.NewJobsRESTClient(ctx, option.WithEndpoint(endpoint), option.WithoutAuthentication())
	}
	return run.NewJobsRESTClient(ctx)
}

func resolveStageJobName(baseName, jobStage string) (string, string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(jobStage))
	switch types.JobStage(normalized) {
	case types.Prepare, types.Transcode, types.Finalize:
		return fmt.Sprintf("%s-%s", baseName, strings.ToLower(normalized)), normalized, nil
	default:
		return "", "", fmt.Errorf("unsupported job stage %q", jobStage)
	}
}

/* Returns operation name, resource name, error */
func RunCloudRunJob(ctx context.Context, client *run.JobsClient, project, region, gcpJobName string, jobId string, jobStage string, taskCount int32) (string, string, error) {
	stageJobName, normalizedStage, err := resolveStageJobName(gcpJobName, jobStage)
	if err != nil {
		return "", "", err
	}

	resourceName := fmt.Sprintf("projects/%s/locations/%s/jobs/%s", project, region, stageJobName)

	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	op, err := client.RunJob(callCtx, &runpb.RunJobRequest{
		Name: resourceName,
		Overrides: &runpb.RunJobRequest_Overrides{
			TaskCount: taskCount,
			ContainerOverrides: []*runpb.RunJobRequest_Overrides_ContainerOverride{
				{
					Env: []*runpb.EnvVar{
						{
							Name: "JOB_ID",
							Values: &runpb.EnvVar_Value{
								Value: jobId,
							},
						},
						{
							Name: "JOB_STAGE",
							Values: &runpb.EnvVar_Value{
								Value: normalizedStage,
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		return "", resourceName, err
	}

	return op.Name(), resourceName, nil
}
