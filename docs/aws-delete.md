# Pulse (`pulse-dev`) — AWS Inspection, Destruction & Verification Guide

Reference guide for inspecting AWS resources, safely destroying the Pulse infrastructure managed by Terraform, and verifying that no unwanted resources remain in `us-east-1`.

> **Cost reminder:** Running this stack 24/7 costs approximately **$90–$110/month**, primarily due to NAT Gateway, ALB, Jenkins EC2 (`t3.medium`), ECS Fargate, EFS, ECR, and CloudWatch.

---

## Prerequisites & Environment Variables

```bash
export AWS_REGION=us-east-1
export NAME=pulse-dev
export EFS_ID=fs-09af38ee1aa240720
```

## 1. Inspect AWS Resources

### ECR — Repository & Images

```bash
aws ecr describe-repositories --repository-names "$NAME" --region "$AWS_REGION" \
  --query 'repositories[0].{uri:repositoryUri,immutable:imageTagMutability,scanOnPush:imageScanningConfiguration.scanOnPush}' --output table

aws ecr describe-images --repository-name "$NAME" --region "$AWS_REGION" \
  --query 'imageDetails[].{tags:imageTags,pushed:imagePushedAt}' --output table
```

### ECS — Cluster, Service & Task Definitions

```bash
aws ecs describe-clusters --clusters "$NAME" --region "$AWS_REGION" \
  --query 'clusters[0].{name:clusterName,status:status,runningTasks:runningTasksCount}' --output table

aws ecs describe-services --cluster "$NAME" --services "$NAME" --region "$AWS_REGION" \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,taskDef:taskDefinition}' --output table

aws ecs list-task-definitions --family-prefix "$NAME" --region "$AWS_REGION" --output table
```

### ALB — Load Balancer & Target Group

```bash
aws elbv2 describe-load-balancers --names "${NAME}-alb" --region "$AWS_REGION" \
  --query 'LoadBalancers[0].{dns:DNSName,state:State.Code}' --output table

aws elbv2 describe-target-groups --names "${NAME}-tg" --region "$AWS_REGION" \
  --query 'TargetGroups[0].{arn:TargetGroupArn,port:Port,healthPath:HealthCheckPath}' --output table
```

### EFS — Persistent Storage

```bash
aws efs describe-file-systems --file-system-id "$EFS_ID" --region "$AWS_REGION" \
  --query 'FileSystems[0].{id:FileSystemId,state:LifeCycleState,encrypted:Encrypted}' --output table
```

### EC2 — Jenkins Instance & SSM

```bash
aws ec2 describe-instances --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-jenkins" "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].{id:InstanceId,state:State.Name,type:InstanceType,privateIp:PrivateIpAddress}' --output table

aws ssm describe-instance-information --region "$AWS_REGION" \
  --filters "Key=InstanceIds,Values=i-036dc9294120bd90e" \
  --query 'InstanceInformationList[0].{id:InstanceId,ping:PingStatus,agent:AgentVersion}' --output table
```

### Networking — VPC, NAT Gateway, EIP & Security Groups

```bash
aws ec2 describe-vpcs --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-vpc" \
  --query 'Vpcs[].{id:VpcId,cidr:CidrBlock}' --output table

aws ec2 describe-nat-gateways --region "$AWS_REGION" \
  --filter "Name=tag:Name,Values=${NAME}-nat" "Name=state,Values=available,pending" \
  --query 'NatGateways[].{id:NatGatewayId,state:State,publicIp:NatGatewayAddresses[0].PublicIp}' --output table

aws ec2 describe-addresses --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-nat-eip" \
  --query 'Addresses[].{publicIp:PublicIp,allocationId:AllocationId}' --output table

aws ec2 describe-security-groups --region "$AWS_REGION" \
  --filters "Name=group-name,Values=${NAME}-*" \
  --query 'SecurityGroups[].{name:GroupName,id:GroupId}' --output table
```

### CloudWatch — Logs, Alarms & SNS

```bash
aws logs describe-log-groups --log-group-name-prefix "/ecs/${NAME}" --region "$AWS_REGION" \
  --query 'logGroups[].{name:logGroupName,retentionDays:retentionInDays}' --output table

aws cloudwatch describe-alarms --alarm-name-prefix "$NAME" --region "$AWS_REGION" \
  --query 'MetricAlarms[].{name:AlarmName,state:StateValue}' --output table

aws sns list-topics --region "$AWS_REGION" \
  --query "Topics[?contains(TopicArn, ':${NAME}-alarms')].TopicArn" --output text
```

### IAM — Roles & Instance Profiles

```bash
aws iam list-roles --query "Roles[?starts_with(RoleName, '${NAME}')].RoleName" --output table

aws iam list-instance-profiles --query "InstanceProfiles[?starts_with(InstanceProfileName, '${NAME}')].InstanceProfileName" --output table
```

---

## 2. Prepare for Infrastructure Destruction

> **WARNING**
>
> - Destroying the infrastructure stops the live application.
> - EFS deletion permanently removes the SQLite database at `/data/pulse.db`.
> - Back up important data before proceeding.
> - Execute Terraform commands from inside the `terraform/` directory.

### Step 1 — Drain ECS Tasks (Optional)

Stop the application gracefully before destroying the infrastructure.

```bash
aws ecs update-service --cluster "$NAME" --service "$NAME" --desired-count 0 --region "$AWS_REGION"

aws ecs wait services-stable --cluster "$NAME" --services "$NAME" --region "$AWS_REGION"
```

### Step 2 — Refresh AWS Credentials

```bash
unset AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN AWS_CREDENTIAL_EXPIRATION

eval "$(aws configure export-credentials --format env)"
```

### Step 3 — Review Terraform Destruction Plan

Before deleting anything, inspect the resources Terraform intends to destroy.

```bash
docker run --rm -it \
  -v "$PWD:/workspace" \
  -w /workspace \
  -e AWS_ACCESS_KEY_ID \
  -e AWS_SECRET_ACCESS_KEY \
  -e AWS_SESSION_TOKEN \
  -e AWS_REGION=us-east-1 \
  --entrypoint terraform \
  pulse-terraform:1.10.5 plan -destroy
```

Review the output carefully. Confirm that the planned resources belong to Pulse and that no unrelated infrastructure will be affected.

---

## 3. Destroy Everything Managed by Terraform

Once the destruction plan has been reviewed, execute:

```bash
docker run --rm -it \
  -v "$PWD:/workspace" \
  -w /workspace \
  -e AWS_ACCESS_KEY_ID \
  -e AWS_SECRET_ACCESS_KEY \
  -e AWS_SESSION_TOKEN \
  -e AWS_REGION=us-east-1 \
  --entrypoint terraform \
  pulse-terraform:1.10.5 destroy
```

When prompted, enter:

```text
yes
```

Wait until Terraform reports successful destruction.

**Important:** Terraform destroys resources tracked in its state. Resources created manually, resources excluded from Terraform state, or resources retained by lifecycle policies may require separate cleanup.

---

## 4. Manual Cleanup — Remaining AWS Resources

Only perform this section if resources remain after `terraform destroy`.

First, inspect the remaining resources using Section 1 and Section 5.

Do not blindly delete resources by name. Verify that each resource belongs exclusively to Pulse before deleting it.

Potential leftovers include:

| Resource | What to check |
|---|---|
| ECR | Repository and remaining images |
| ECS | Clusters, services, tasks and task definitions |
| ELB | Load balancers, listeners and target groups |
| EFS | File system and mount targets |
| EC2 | Jenkins instances and associated volumes |
| Networking | NAT gateways, Elastic IPs, ENIs, subnets and VPC |
| Security | Security groups and network ACLs |
| CloudWatch | Log groups and alarms |
| SNS | Topics and subscriptions |
| IAM | Roles, policies and instance profiles |

### Important cleanup considerations

- **ECR:** A repository must have its images removed before deletion unless force deletion is explicitly enabled.
- **ECS:** Running services and tasks must be stopped before removing their cluster. Task-definition revisions may need deregistration.
- **ALB:** Listeners and associated dependencies must be removed before deleting certain load-balancer resources.
- **EFS:** Mount targets must be deleted before deleting the file system.
- **NAT Gateway:** Wait until the NAT Gateway reaches the deleted state before checking or releasing its Elastic IP.
- **VPC:** Remove dependent resources such as ENIs, NAT gateways, endpoints and subnets before deleting the VPC.
- **IAM:** Remove role attachments, inline policies and instance-profile associations before deleting roles.
- **EC2:** Check for leftover EBS volumes and snapshots separately.

Avoid manually deleting Terraform-managed resources while Terraform is still running or attempting destruction.

---

## 5. Verify Nothing Is Left Behind

Run the following commands after Terraform destruction and any necessary manual cleanup.

### Environment Variables

```bash
export AWS_REGION=us-east-1
export NAME=pulse-dev
export EFS_ID=fs-09af38ee1aa240720
```

### ECR — Repository

```bash
aws ecr describe-repositories --region "$AWS_REGION" \
  --query "repositories[?repositoryName=='${NAME}'].repositoryName" --output text
```

### ECS — Clusters

```bash
aws ecs list-clusters --region "$AWS_REGION" \
  --query "clusterArns[?contains(@, '/${NAME}')]" --output text
```

### EC2 — Jenkins Instance

```bash
aws ec2 describe-instances --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-jenkins" "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].InstanceId' --output text
```

### ALB — Load Balancer & Target Group

```bash
aws elbv2 describe-load-balancers --region "$AWS_REGION" \
  --query "LoadBalancers[?LoadBalancerName=='${NAME}-alb'].LoadBalancerName" --output text

aws elbv2 describe-target-groups --region "$AWS_REGION" \
  --query "TargetGroups[?TargetGroupName=='${NAME}-tg'].TargetGroupName" --output text
```

### CloudWatch — Logs & Alarms

```bash
aws logs describe-log-groups --log-group-name-prefix "/ecs/${NAME}" --region "$AWS_REGION" \
  --query 'logGroups[].logGroupName' --output text

aws cloudwatch describe-alarms --alarm-name-prefix "$NAME" --region "$AWS_REGION" \
  --query 'MetricAlarms[].AlarmName' --output text
```

### Networking — NAT Gateway & Elastic IP

```bash
aws ec2 describe-nat-gateways --region "$AWS_REGION" \
  --filter "Name=tag:Name,Values=${NAME}-nat" "Name=state,Values=available,pending" \
  --query 'NatGateways[].NatGatewayId' --output text

aws ec2 describe-addresses --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-nat-eip" \
  --query 'Addresses[].AllocationId' --output text
```

### IAM — Roles & Instance Profiles

```bash
aws iam list-roles \
  --query "Roles[?starts_with(RoleName, '${NAME}')].RoleName" --output table

aws iam list-instance-profiles \
  --query "InstanceProfiles[?starts_with(InstanceProfileName, '${NAME}')].InstanceProfileName" --output table
```

### EFS — Persistent Storage

```bash
aws efs describe-file-systems --file-system-id "$EFS_ID" --region "$AWS_REGION" \
  --query 'FileSystems[0].FileSystemId' --output text
```

Expected result:

```text
FileSystemNotFound
```

---

## 6. Final Cleanup Checklist

- [ ] ECR repository and images removed.
- [ ] ECS cluster, services and tasks removed.
- [ ] ECS task definitions deregistered or otherwise accounted for.
- [ ] ALB, target groups and listeners removed.
- [ ] EFS file system and mount targets removed.
- [ ] Jenkins EC2 instance terminated.
- [ ] Associated EBS volumes checked.
- [ ] VPC and networking resources removed.
- [ ] NAT Gateway deleted.
- [ ] Elastic IP released.
- [ ] Security groups removed.
- [ ] CloudWatch log groups removed.
- [ ] CloudWatch alarms removed.
- [ ] SNS topic and subscriptions removed.
- [ ] IAM roles, policies and instance profiles removed.
- [ ] Remaining ENIs, snapshots and unattached resources checked.
- [ ] Terraform state confirms successful destruction.

**Final completion criteria:** All Pulse-managed AWS resources have been destroyed, any remaining resources have been investigated and cleaned up, and no unnecessary AWS infrastructure charges continue accumulating.