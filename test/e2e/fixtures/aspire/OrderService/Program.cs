using Dapr.Workflow;

var builder = WebApplication.CreateBuilder(args);
// Dapr 1.18+ auto-discovers workflows and activities; no explicit
// RegisterWorkflow/RegisterActivity calls are required.
builder.Services.AddDaprWorkflow();

var app = builder.Build();

app.MapGet("/healthz", () => Results.Ok());

// Schedule the order workflow once the sidecar is ready. When it completes,
// start the approval workflow, let it reach its wait, then raise "approve".
_ = Task.Run(async () =>
{
    using var scope = app.Services.CreateScope();
    var client = scope.ServiceProvider.GetRequiredService<DaprWorkflowClient>();
    var scheduled = false;
    for (var i = 0; i < 30; i++)
    {
        try
        {
            await client.ScheduleNewWorkflowAsync(
                name: nameof(OrderWorkflow),
                instanceId: "e2e-order-1",
                input: "order");
            scheduled = true;
            break;
        }
        catch
        {
            await Task.Delay(TimeSpan.FromSeconds(2));
        }
    }
    if (!scheduled)
    {
        app.Logger.LogError("could not schedule e2e-order-1 after 30 tries");
        return;
    }

    // Log any failure: without this the exception is lost and the e2e test only
    // reports that the instance never completed.
    try
    {
        await client.WaitForWorkflowCompletionAsync("e2e-order-1");
        await client.ScheduleNewWorkflowAsync(
            name: nameof(ApprovalWorkflow),
            instanceId: "e2e-approval-1");
        await client.WaitForWorkflowStartAsync("e2e-approval-1");
        await Task.Delay(TimeSpan.FromSeconds(1));
        await client.RaiseEventAsync("e2e-approval-1", "approve", "ok");
        await client.WaitForWorkflowCompletionAsync("e2e-approval-1");
    }
    catch (Exception ex)
    {
        app.Logger.LogError(ex, "approval fixture failed");
    }
});

app.Run();

sealed class OrderWorkflow : Workflow<string, string>
{
    public override async Task<string> RunAsync(WorkflowContext context, string input)
        => await context.CallActivityAsync<string>(nameof(NotifyActivity), input);
}

// ApprovalWorkflow waits for an "approve" external event with no timeout.
// It passes Timeout.InfiniteTimeSpan rather than calling the overload without
// a timeout: only the TimeSpan overload makes the SDK record the wait as a
// TimerCreated (external-event origin, indefinite fire time). The overload
// without a timeout records no timer at all.
sealed class ApprovalWorkflow : Workflow<string?, string>
{
    public override async Task<string> RunAsync(WorkflowContext context, string? input)
        => await context.WaitForExternalEventAsync<string>("approve", Timeout.InfiniteTimeSpan);
}

sealed class NotifyActivity : WorkflowActivity<string, string>
{
    public override Task<string> RunAsync(WorkflowActivityContext context, string input)
        => Task.FromResult($"notified:{input}");
}
