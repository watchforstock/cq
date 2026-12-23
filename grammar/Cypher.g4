grammar Cypher;

query
    : MATCH pattern whereClause? withClause? RETURN returnItems orderByClause? skipClause? limitClause? SEMI? EOF
    ;

pattern
    : nodePattern relationshipPattern*
    ;

relationshipPattern
    : (
        MINUS LBRACK relationshipDetail? RBRACK (ARROW | MINUS)
        | LEFT_ARROW LBRACK relationshipDetail? RBRACK MINUS
    ) nodePattern
    ;

nodePattern
    : LPAREN (variable (COLON variable (COLON variable)?)? | COLON variable (COLON variable)?) propertyMap? RPAREN
    ;

relationshipDetail
    : variable (COLON variable)? propertyMap?
    | COLON variable propertyMap?
    | propertyMap
    ;

propertyMap
    : LBRACE (propertyEntry (COMMA propertyEntry)*)? RBRACE
    ;

propertyEntry
    : propertyKey COLON literal
    ;

propertyKey
    : variable
    | STRING
    ;

whereClause
    : WHERE orCondition
    ;

orCondition
    : andCondition (OR andCondition)*
    ;

andCondition
    : booleanPrimary (AND booleanPrimary)*
    ;

booleanPrimary
    : NOT booleanPrimary
    | predicate
    | LPAREN orCondition RPAREN
    ;

withClause
    : WITH withItem (COMMA withItem)* havingClause?
    ;

withItem
    : variable
    | COUNT LPAREN variable RPAREN AS variable
    ;

havingClause
    : WHERE aggregatePredicate (AND aggregatePredicate)*
    ;

aggregatePredicate
    : variable comparisonOperator literal
    ;

valueExpression
    : propertyReference
    | functionCall
    | literal
    ;

propertyReference
    : variable DOT variable
    ;

functionCall
    : IDENTIFIER LPAREN valueExpression RPAREN
    ;

predicate
    : valueExpression (
        comparisonOperator valueExpression
        | NOT? IN LPAREN literal (COMMA literal)* RPAREN
        | IS NOT? NULL
        | NOT? CONTAINS valueExpression
        | NOT? STARTS WITH valueExpression
        | NOT? ENDS WITH valueExpression
    )
    ;

orderByClause
    : ORDER BY orderItem (COMMA orderItem)*
    ;

orderItem
    : variable (DOT variable)? (ASC | DESC)?
    ;

skipClause
    : SKIP_KW NUMBER
    ;

limitClause
    : LIMIT NUMBER
    ;

comparisonOperator
    : EQ
    | NEQ
    | LT
    | LTE
    | GT
    | GTE
    ;

literal
    : STRING
    | NUMBER
    | TRUE
    | FALSE
    | NULL
    ;

returnItems
    : STAR
    | returnItem (COMMA returnItem)*
    ;

returnItem
    : variable (DOT variable)? (AS variable)?
    ;

variable
    : IDENTIFIER
    ;

MATCH: M A T C H;
WHERE: W H E R E;
RETURN: R E T U R N;
WITH: W I T H;
COUNT: C O U N T;
AND: A N D;
OR: O R;
AS: A S;
IN: I N;
IS: I S;
NOT: N O T;
CONTAINS: C O N T A I N S;
STARTS: S T A R T S;
ENDS: E N D S;
ORDER: O R D E R;
BY: B Y;
ASC: A S C;
DESC: D E S C;
SKIP_KW: S K I P;
LIMIT: L I M I T;
TRUE: T R U E;
FALSE: F A L S E;
NULL: N U L L;
ARROW: '->';
LEFT_ARROW: '<-';
LTE: '<=';
GTE: '>=';
NEQ: '!=' | '<>';
EQ: '=';
LT: '<';
GT: '>';
MINUS: '-';
COLON: ':';
DOT: '.';
COMMA: ',';
LPAREN: '(';
RPAREN: ')';
LBRACK: '[';
RBRACK: ']';
LBRACE: '{';
RBRACE: '}';
STAR: '*';
SEMI: ';';
NUMBER: '-'? [0-9]+ ('.' [0-9]+)?;
STRING
    : '\'' ( '\\' . | ~['\\] )* '\''
    | '"' ( '\\' . | ~["\\] )* '"'
    ;
IDENTIFIER: [a-zA-Z_] [a-zA-Z_0-9]*;
WS: [ \t\r\n]+ -> skip;

fragment A: [aA];
fragment B: [bB];
fragment C: [cC];
fragment D: [dD];
fragment E: [eE];
fragment F: [fF];
fragment H: [hH];
fragment I: [iI];
fragment K: [kK];
fragment L: [lL];
fragment M: [mM];
fragment P: [pP];
fragment N: [nN];
fragment O: [oO];
fragment R: [rR];
fragment S: [sS];
fragment T: [tT];
fragment U: [uU];
fragment W: [wW];
fragment Y: [yY];
