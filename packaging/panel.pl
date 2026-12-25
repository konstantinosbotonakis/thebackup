#!/usr/local/cpanel/3rdparty/bin/perl
use strict;
use warnings;
use lib '/usr/local/cpanel';

my $who = getpwuid($>);
die "Invalid panel session" unless defined($who) && defined($ENV{REMOTE_USER}) && $who eq $ENV{REMOTE_USER};
my $account = $0 =~ /index\.live\.pl$/;
die "Invalid account session" if $> == 0 && $account;

my $live;
if ($account) {
    require Cpanel::LiveAPI;
    $live = Cpanel::LiveAPI->new();

    # The icon follows this feature, but anybody who is signed in can type the
    # address. cPanel answers for the person, including team users whose role
    # leaves this feature out.
    my $answer = $live->uapi('Features', 'has_feature', { name => 'thebackup' });
    if (!$answer->{cpanelresult}{result}{data}) {
        print "Status: 403 Forbidden\r\nContent-Type: text/plain; charset=utf-8\r\nCache-Control: no-store\r\n\r\n",
          "Your account or your role does not include TheBackup.\n",
          "Ο λογαριασμός ή ο ρόλος σας δεν περιλαμβάνει το TheBackup.\n";
        $live->end();
        exit;
    }
}

# WHM and cPanel supply the header and menu. A same-origin frame keeps their
# styles and scripts separate from the panel, which has a stricter policy.
if (($ENV{REQUEST_METHOD} // '') eq 'GET' && ($ENV{QUERY_STRING} // '') !~ /\Aview=panel(?:&lang=(?:el|en))?\z/) {
    print "Content-Type: text/html; charset=utf-8\r\nCache-Control: no-store\r\n\r\n";
    my $frame = <<'HTML';
<style>
#masterContainer, #contentContainer, #content { padding: 0; }
#content > .container-lg { max-width: none; }
.cp-layout-footer, #content .page-header { display: none; }
#thebackup { display: block; width: 100%; height: 80vh; border: 0; color-scheme: light; }
</style>
<iframe id="thebackup" title="TheBackup"></iframe>
<script>
(() => {
  const frame = document.getElementById("thebackup");
  const fit = () => {
    const top = frame.getBoundingClientRect().top + window.scrollY;
    frame.style.height = Math.max(480, window.innerHeight - top) + "px";
  };
  new ResizeObserver(fit).observe(document.body);
  window.addEventListener("resize", fit);
  fit();
  let language;
  try {
    language = localStorage.getItem("thebackup.language");
  } catch {}
  frame.src = "?view=panel" + (language === "el" ? "&lang=el" : "");
})();
</script>
HTML
    if ($live) {
        print $live->header('TheBackup'), $frame, $live->footer();
        $live->end();
        exit;
    }
    require Whostmgr::ACLS;
    require Whostmgr::HTMLInterface;
    Whostmgr::ACLS::init_acls();
    Whostmgr::HTMLInterface::defheader('TheBackup', undef, '/cgi/addon_thebackup.cgi', 1, 1, undef, undef, 'jupiter');
    print $frame;
    Whostmgr::HTMLInterface::deffooter(undef, 1, undef, 'jupiter');
    exit;
}

# cpsrvd can strip Origin and split HTTP_HOST from its TLS port. Only
# reconstruct an absent origin from a matching HTTPS referrer on that port.
my $host = $ENV{HTTP_HOST} // '';
my $port = $ENV{SERVER_PORT} // '';
if (($ENV{HTTPS} // '') eq 'on' && $host =~ /\A(?:[a-zA-Z0-9._-]+|\[[0-9a-fA-F:]+\])\z/ && $port =~ /\A(?:2083|2087|443)\z/) {
    $host .= ":$port" if $port ne '443';
    $ENV{HTTP_HOST} = $host;
    my $origin = "https://$host";
    if (!defined($ENV{HTTP_ORIGIN}) && index($ENV{HTTP_REFERER} // '', "$origin/") == 0) {
        $ENV{HTTP_ORIGIN} = $origin;
    }
}

# Keep the LiveAPI connection open until the CGI response has finished.
system { '/usr/local/thebackup/thebackup' } '/usr/local/thebackup/thebackup', 'panel';
my $status = $?;
$live->end() if $live;
die "Service unavailable" if $status;
