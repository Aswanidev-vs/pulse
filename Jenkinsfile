// Pulse CI/CD - declarative pipeline for the Jenkins host provisioned by terraform/modules/jenkins.
//
// Credentials: none are stored in Jenkins. The EC2 instance profile supplies short-lived AWS
// credentials to the aws CLI, scoped to this ECR repository, this ECS service and the two Pulse
// task roles. The pipeline never pushes `latest`: every deploy is an immutable commit SHA tag.

pipeline {
    agent any

    options {
        timestamps()
        disableConcurrentBuilds()
        skipDefaultCheckout(true)
        buildDiscarder(logRotator(numToKeepStr: '20'))
        timeout(time: 45, unit: 'MINUTES')
    }

    parameters {
        string(name: 'AWS_REGION', defaultValue: 'us-east-1', description: 'AWS region containing the ECR repository, ECS cluster and ECS service')
        string(name: 'ECR_REPOSITORY', defaultValue: 'pulse-dev', description: 'ECR repository name (terraform output ecr_repository_name)')
        string(name: 'ECS_CLUSTER', defaultValue: 'pulse-dev', description: 'ECS cluster name (terraform output ecs_cluster_name)')
        string(name: 'ECS_SERVICE', defaultValue: 'pulse-dev', description: 'ECS service name (terraform output ecs_service_name)')
        string(name: 'TASK_DEFINITION_FAMILY', defaultValue: 'pulse-dev', description: 'ECS task definition family (terraform output task_definition_family)')
        string(name: 'CONTAINER_NAME', defaultValue: 'pulse', description: 'Container name inside the task definition (terraform output container_name)')
        string(name: 'APP_URL', defaultValue: '', description: 'Optional public ALB URL (terraform output app_url) for an end-to-end /healthz check after deploy')
    }

    environment {
        PATH = '/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin'
        CGO_ENABLED = '1'
        TRIVY_IMAGE = 'aquasec/trivy:0.77.0'
    }

    stages {
        stage('Checkout') {
            steps {
                checkout scm
                script {
                    env.GIT_SHA = sh(script: 'git rev-parse HEAD', returnStdout: true).trim()
                    env.SHORT_SHA = env.GIT_SHA.take(8)
                    env.PULSE_LOCAL_IMAGE = "pulse-ci:${env.GIT_SHA}"
                    env.IMAGE_URI = ''
                    env.TASK_DEF_ARN = ''
                }
                echo "Commit ${env.GIT_SHA} will be built as ${env.PULSE_LOCAL_IMAGE}"
            }
        }

        stage('Format check') {
            steps {
                sh '''set -eu
files="$(gofmt -l cmd internal web/embed.go)"
if [ -n "$files" ]; then
    echo "These files need gofmt:"
    echo "$files"
    exit 1
fi
echo "gofmt: clean"
'''
            }
        }

        stage('Go tests') {
            steps {
                sh 'CGO_ENABLED=1 go test -count=1 ./...'
            }
        }

        stage('Static analysis') {
            steps {
                sh 'CGO_ENABLED=1 go vet ./...'
            }
        }

        stage('Build image') {
            steps {
                sh '''set -eu
echo "Building $PULSE_LOCAL_IMAGE with VERSION=$GIT_SHA"
docker build --build-arg VERSION="$GIT_SHA" -t "$PULSE_LOCAL_IMAGE" .
docker image inspect "$PULSE_LOCAL_IMAGE" --format 'Image ID {{.Id}} size {{.Size}} bytes'
'''
            }
        }

        stage('Vulnerability scan') {
            steps {
                sh '''set -eu
echo "Scanning $PULSE_LOCAL_IMAGE with $TRIVY_IMAGE (fails on fixable HIGH or CRITICAL vulnerabilities)"
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock:ro -v pulse-trivy-cache:/root/.cache/trivy "$TRIVY_IMAGE" image --exit-code 1 --ignore-unfixed --no-progress --scanners vuln --severity HIGH,CRITICAL "$PULSE_LOCAL_IMAGE"
'''
            }
        }

        stage('Push to ECR') {
            steps {
                sh '''set -eu
ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text --region "$AWS_REGION")"
ECR_REGISTRY="$ACCOUNT_ID.dkr.ecr.$AWS_REGION.amazonaws.com"
aws ecr describe-repositories --repository-names "$ECR_REPOSITORY" --region "$AWS_REGION" --query 'repositories[0].repositoryUri' --output text
aws ecr get-login-password --region "$AWS_REGION" | docker login --username AWS --password-stdin "$ECR_REGISTRY"
IMAGE_URI="$ECR_REGISTRY/$ECR_REPOSITORY:$GIT_SHA"
docker tag "$PULSE_LOCAL_IMAGE" "$IMAGE_URI"
docker push "$IMAGE_URI"
{
    echo "ECR_REGISTRY=$ECR_REGISTRY"
    echo "IMAGE_URI=$IMAGE_URI"
} > .pulse-deploy.env
echo "Pushed immutable image $IMAGE_URI"
'''
            }
        }

        stage('Register task definition') {
            steps {
                sh '''set -eu
. ./.pulse-deploy.env
test -n "$IMAGE_URI"
echo "Rendering $TASK_DEFINITION_FAMILY with $CONTAINER_NAME -> $IMAGE_URI"
aws ecs describe-task-definition --task-definition "$TASK_DEFINITION_FAMILY" --region "$AWS_REGION" --query taskDefinition > taskdef.current.json
jq --arg IMAGE "$IMAGE_URI" --arg CONTAINER "$CONTAINER_NAME" '.containerDefinitions = (.containerDefinitions | map(if .name == $CONTAINER then .image = $IMAGE else . end)) | del(.taskDefinitionArn, .revision, .status, .requiresAttributes, .compatibilities, .registeredAt, .registeredBy, .deregisteredAt)' taskdef.current.json > taskdef.next.json
jq -e --arg IMAGE "$IMAGE_URI" --arg CONTAINER "$CONTAINER_NAME" 'any(.containerDefinitions[]; .name == $CONTAINER and .image == $IMAGE)' taskdef.next.json > /dev/null
if jq -e 'has("taskDefinitionArn") or has("revision") or has("status") or has("requiresAttributes") or has("compatibilities") or has("registeredAt") or has("registeredBy") or has("deregisteredAt")' taskdef.next.json > /dev/null; then
    echo "ERROR: read-only task definition fields are still present" >&2
    exit 1
fi
jq '{family: .family, containers: [.containerDefinitions[] | {name: .name, image: .image}], volumes: ((.volumes // []) | map(.name))}' taskdef.next.json
NEW_TASK_DEF_ARN="$(aws ecs register-task-definition --cli-input-json file://taskdef.next.json --region "$AWS_REGION" --query 'taskDefinition.taskDefinitionArn' --output text)"
case "$NEW_TASK_DEF_ARN" in
    arn:aws:ecs:*) ;;
    *) echo "ERROR: unexpected register-task-definition response: $NEW_TASK_DEF_ARN" >&2; exit 1 ;;
esac
echo "TASK_DEF_ARN=$NEW_TASK_DEF_ARN" >> .pulse-deploy.env
echo "Registered $NEW_TASK_DEF_ARN"
'''
            }
        }

        stage('Deploy to ECS') {
            steps {
                sh '''set -eu
. ./.pulse-deploy.env
echo "Updating $ECS_SERVICE on $ECS_CLUSTER to $TASK_DEF_ARN"
aws ecs update-service --cluster "$ECS_CLUSTER" --service "$ECS_SERVICE" --task-definition "$TASK_DEF_ARN" --region "$AWS_REGION" --query 'service.{serviceName:serviceName,taskDefinition:taskDefinition,desiredCount:desiredCount}' --output json
'''
                timeout(time: 15, unit: 'MINUTES') {
                    sh '''set -eu
echo "Waiting for $ECS_SERVICE to reach a steady state (single-task rollout stops the old task before starting the new one)"
aws ecs wait services-stable --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION"
echo "ECS reports the service is stable"
'''
                }
                sh '''set -eu
. ./.pulse-deploy.env
SUMMARY="$(aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,taskDefinition:taskDefinition,deploymentCount:length(deployments),rolloutState:deployments[0].rolloutState,rolloutStateReason:deployments[0].rolloutStateReason}' --output json)"
echo "$SUMMARY"
if ! echo "$SUMMARY" | jq -e --arg TD "$TASK_DEF_ARN" '.status == "ACTIVE" and .desired == .running and .desired > 0 and .deploymentCount == 1 and .taskDefinition == $TD and .rolloutState == "COMPLETED"' > /dev/null; then
    echo "ERROR: ECS service did not converge on $TASK_DEF_ARN with a single healthy deployment" >&2
    exit 1
fi
echo "Deployment verified: $TASK_DEF_ARN is running"
'''
                script {
                    if (params.APP_URL?.trim()) {
                        sh '''set -eu
BASE_URL="${APP_URL%/}"
echo "End-to-end health check: $BASE_URL/healthz"
curl -fsS --retry 10 --retry-delay 6 --retry-all-errors --max-time 5 "$BASE_URL/healthz"
echo
'''
                    } else {
                        echo 'APP_URL is empty - skipping the end-to-end /healthz check.'
                    }
                }
            }
        }
    }

    post {
        always {
            sh '''set +e
echo "---- Pulse build summary ----"
if [ -f .pulse-deploy.env ]; then
    sed 's/^/  /' .pulse-deploy.env
fi
if [ -n "${PULSE_LOCAL_IMAGE:-}" ]; then
    docker image rm "$PULSE_LOCAL_IMAGE" > /dev/null 2>&1 || true
fi
if [ -f .pulse-deploy.env ]; then
    . ./.pulse-deploy.env
    if [ -n "${ECR_REGISTRY:-}" ]; then
        docker logout "$ECR_REGISTRY" > /dev/null 2>&1 || true
    fi
fi
echo "Commit: ${GIT_SHA:-unknown}"
'''
            echo "Pipeline finished with ${currentBuild.currentResult}"
        }
    }
}
