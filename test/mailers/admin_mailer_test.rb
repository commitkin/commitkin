require "test_helper"

class AdminMailerTest < ActionMailer::TestCase
  test "user_created sends email with user details" do
    user = create(:user, name: "Jane Doe", email: "jane@example.com")

    email = AdminMailer.with(user: user).user_created.deliver_now

    assert_equal [ ENV.fetch("COMMITKIN_ADMIN_EMAIL", "admin@example.invalid") ], email.to
    assert_includes email.subject, "Jane Doe"
    body = email.html_part ? email.html_part.body.to_s : email.body.to_s
    assert_includes body, "Jane Doe"
    assert_includes body, "jane@example.com"
    assert_includes body, user.github_id.to_s
  end

  test "installation_created sends email with installation details" do
    installation = create(:github_installation)
    installation.account.update!(login: "acme-org")

    email = AdminMailer.with(installation: installation).installation_created.deliver_now

    assert_equal [ ENV.fetch("COMMITKIN_ADMIN_EMAIL", "admin@example.invalid") ], email.to
    assert_includes email.subject, "acme-org"
    assert_includes email.subject, installation.github_id.to_s
    body = email.html_part ? email.html_part.body.to_s : email.body.to_s
    assert_includes body, "acme-org"
    assert_includes body, installation.account_type
    assert_includes body, installation.github_id.to_s
  end
end
